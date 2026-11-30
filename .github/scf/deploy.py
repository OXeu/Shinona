#!/usr/bin/env python3
"""Upload the archive to COS, then point the Tencent function at it."""

import hashlib
import json
import os
import sys
import time

from qcloud_cos import CosConfig, CosS3Client
from qcloud_cos.cos_exception import CosClientError, CosServiceError
from tencentcloud.common import credential
from tencentcloud.common.profile.client_profile import ClientProfile
from tencentcloud.common.profile.http_profile import HttpProfile
from tencentcloud.scf.v20180416 import scf_client, models

REGION = os.environ["SCF_REGION"]
FUNCTION = os.environ["SCF_FUNCTION_NAME"]
ARCHIVE = os.environ["SCF_ARCHIVE"]
BUCKET = os.environ["SCF_COS_BUCKET"]
BUCKET_REGION = os.environ.get("SCF_COS_REGION") or REGION
VPC_ID = os.environ["SCF_VPC_ID"]
SUBNET_ID = os.environ["SCF_SUBNET_ID"]
ENVIRONMENT_FILE = os.path.join(os.environ.get("TMPDIR", ".tmp"), "runtime.env")
SETTLE_SECONDS = 300
POLL_SECONDS = 10

# One PUT of the whole archive failed with UserNetworkTooSlow, so the upload
# runs in small parts over several connections.
UPLOAD_PART_MIB = 4
UPLOAD_THREADS = 4
UPLOAD_TIMEOUT_SECONDS = 120
UPLOAD_ATTEMPTS = 4
UPLOAD_RETRIES_PER_PART = 6
ACCELERATE_DOMAIN = "cos.accelerate.myqcloud.com"

# The function keeps its data in MySQL, so a runtime environment without a
# MySQL URL would deploy a function that cannot open the store.
REQUIRED_KEYS = ("SHINONA_DATABASE", "SHINONA_WEB_ORIGIN")
DATABASE_SCHEMES = ("mysql://",)


def credentials():
    return credential.Credential(os.environ["TENCENT_SECRET_ID"], os.environ["TENCENT_SECRET_KEY"])


def client():
    profile = ClientProfile()
    profile.httpProfile.endpoint = "scf.tencentcloudapi.com"
    return scf_client.ScfClient(credentials(), REGION, profile)


def cos_client():
    accelerate = os.environ.get("SCF_COS_ACCELERATE", "true").lower() != "false"
    settings = dict(
        Region=BUCKET_REGION,
        SecretId=os.environ["TENCENT_SECRET_ID"],
        SecretKey=os.environ["TENCENT_SECRET_KEY"],
        Scheme="https",
        Timeout=UPLOAD_TIMEOUT_SECONDS,
        KeepAlive=True,
    )
    if accelerate:
        # The runner reaches the bucket across a long path, and the global
        # acceleration endpoint moves the last hop inside the provider network.
        settings["Domain"] = ACCELERATE_DOMAIN
        settings["EnableOldDomain"] = False
    config = CosConfig(**settings)
    return CosS3Client(config, retry=UPLOAD_RETRIES_PER_PART)


def runtime_environment():
    settings = {}
    with open(ENVIRONMENT_FILE, encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            key, value = line.split("=", 1)
            settings[key] = value
    for key in REQUIRED_KEYS:
        if not settings.get(key):
            sys.exit(f"SCF_RUNTIME_ENV must set {key}")
    database = settings["SHINONA_DATABASE"]
    if not database.startswith(DATABASE_SCHEMES):
        sys.exit(f"SHINONA_DATABASE must be a MySQL URL, not {database!r}")
    return settings


def archive_digest():
    digest = hashlib.sha256()
    with open(ARCHIVE, "rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def bucket_region(cos):
    # The query answers with the text of an XML element, and COS leaves it blank
    # for a bucket in the default region, so the text needs trimming before any
    # comparison. An unreadable answer is a warning: the upload itself is the
    # check that matters, and a wrong region shows up as a redirect.
    try:
        location = cos.get_bucket_location(Bucket=BUCKET)
    except (CosClientError, CosServiceError) as failure:
        print(f"cannot read the region of {BUCKET}: {failure}")
        return
    region = str(location.get("LocationConstraint") or location.get("Location") or "").strip()
    if not region:
        print(f"bucket {BUCKET} reports no region, which means the default region {BUCKET_REGION}")
        return
    if region != BUCKET_REGION:
        sys.exit(f"{BUCKET} is in {region} but SCF_COS_REGION says {BUCKET_REGION}")
    print(f"bucket {BUCKET} answers from {region}")


def upload_part(cos, key):
    cos.upload_file(
        Bucket=BUCKET,
        Key=key,
        LocalFilePath=ARCHIVE,
        PartSize=UPLOAD_PART_MIB,
        MAXThread=UPLOAD_THREADS,
    )


def upload(digest):
    # The key carries the content digest, so a new archive never reuses an
    # object that a previous function version points at. It also stays the same
    # across attempts, which lets a retry continue from the parts that arrived.
    key = f"shinona/{digest}.zip"
    expected = os.path.getsize(ARCHIVE)
    cos = cos_client()
    bucket_region(cos)
    for attempt in range(1, UPLOAD_ATTEMPTS + 1):
        try:
            upload_part(cos, key)
            break
        except (CosClientError, CosServiceError) as failure:
            print(f"upload attempt {attempt} of {UPLOAD_ATTEMPTS} failed: {failure}")
            if attempt == UPLOAD_ATTEMPTS:
                sys.exit(f"giving up after {UPLOAD_ATTEMPTS} attempts: {failure}")
            time.sleep(5 * attempt)
    head = cos.head_object(Bucket=BUCKET, Key=key)
    size = int(head["Content-Length"])
    if size != expected:
        sys.exit(f"{BUCKET}/{key} holds {size} bytes, expected {expected}")
    print(f"uploaded {ARCHIVE} to {BUCKET}/{key}: {size} bytes in parts of {UPLOAD_PART_MIB} MiB")
    return key


def update(scf, settings, key):
    code = models.Code()
    code.CosBucketName = BUCKET
    code.CosObjectName = "/" + key
    code.CosBucketRegion = BUCKET_REGION
    variables = []
    for name, value in settings.items():
        variable = models.Variable()
        variable.Key = name
        variable.Value = value
        variables.append(variable)
    environment = models.Environment()
    environment.Variables = variables
    vpc = models.VpcConfig()
    vpc.VpcId = VPC_ID
    vpc.SubnetId = SUBNET_ID
    request = models.UpdateFunctionConfigurationRequest()
    request.FunctionName = FUNCTION
    request.Runtime = "CustomRuntime"
    request.Handler = "scf_bootstrap"
    request.Code = code
    request.Environment = environment
    request.VpcConfig = vpc
    response = scf.UpdateFunctionConfiguration(request)
    print(f"updated {FUNCTION} from {BUCKET}/{key} in {VPC_ID}/{SUBNET_ID}: {response.RequestId}")


def settle(scf):
    deadline = time.monotonic() + SETTLE_SECONDS
    while time.monotonic() < deadline:
        request = models.GetFunctionRequest()
        request.FunctionName = FUNCTION
        function = scf.GetFunction(request).FunctionInfo
        status = function.Status
        print(f"status={status} status_reason={function.StatusReason or ''}")
        if status == "Active":
            return
        if status in {"CreateFailed", "UpdateFailed", "DeleteFailed"}:
            sys.exit(f"{FUNCTION} reached {status}: {function.StatusReason}")
        time.sleep(POLL_SECONDS)
    sys.exit(f"{FUNCTION} did not become active within {SETTLE_SECONDS} seconds")


def main():
    settings = runtime_environment()
    if not os.path.exists(ARCHIVE):
        sys.exit(f"SCF_ARCHIVE does not exist: {ARCHIVE}")
    key = upload(archive_digest())
    scf = client()
    update(scf, settings, key)
    settle(scf)
    print(json.dumps({"function": FUNCTION, "object": f"{BUCKET}/{key}", "region": REGION, "vpc": VPC_ID}))


if __name__ == "__main__":
    main()