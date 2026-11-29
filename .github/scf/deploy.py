#!/usr/bin/env python3
"""Send the archive to the Tencent function and wait for it to settle."""

import base64
import json
import os
import sys
import time

from tencentcloud.common import credential
from tencentcloud.common.profile.client_profile import ClientProfile
from tencentcloud.common.profile.http_profile import HttpProfile
from tencentcloud.scf.v20180416 import scf_client, models

REGION = os.environ["SCF_REGION"]
FUNCTION = os.environ["SCF_FUNCTION_NAME"]
ARCHIVE = os.environ["SCF_ARCHIVE"]
VPC_ID = os.environ["SCF_VPC_ID"]
SUBNET_ID = os.environ["SCF_SUBNET_ID"]
ENVIRONMENT_FILE = os.path.join(os.environ.get("TMPDIR", ".tmp"), "runtime.env")
SETTLE_SECONDS = 300
POLL_SECONDS = 10

# UpdateFunctionCode accepts a base64 archive of up to 20 MB.
ZIP_LIMIT_BYTES = 20000000

# The function keeps its data in MySQL, so a runtime environment without a
# MySQL URL would deploy a function that cannot open the store.
REQUIRED_KEYS = ("SHINONA_DATABASE", "SHINONA_WEB_ORIGIN")
DATABASE_SCHEMES = ("mysql://",)


def client():
    profile = ClientProfile()
    profile.httpProfile.endpoint = "scf.tencentcloudapi.com"
    credentials = credential.Credential(os.environ["TENCENT_SECRET_ID"], os.environ["TENCENT_SECRET_KEY"])
    return scf_client.ScfClient(credentials, REGION, profile)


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


def archive_field():
    with open(ARCHIVE, "rb") as handle:
        raw = handle.read()
    encoded = base64.b64encode(raw).decode("ascii")
    if len(encoded) > ZIP_LIMIT_BYTES:
        sys.exit(
            f"the encoded archive is {len(encoded)} bytes and the limit is {ZIP_LIMIT_BYTES}; "
            "the archive needs {raw} bytes before encoding".format(raw=len(raw))
        )
    print(f"archive {len(raw)} bytes, encoded {len(encoded)} bytes, limit {ZIP_LIMIT_BYTES}")
    return encoded


def variables(settings):
    items = []
    for key, value in settings.items():
        variable = models.Variable()
        variable.Key = key
        variable.Value = value
        items.append(variable)
    return items


def configure(scf, settings):
    environment = models.Environment()
    environment.Variables = variables(settings)
    vpc = models.VpcConfig()
    vpc.VpcId = VPC_ID
    vpc.SubnetId = SUBNET_ID
    request = models.UpdateFunctionConfigurationRequest()
    request.FunctionName = FUNCTION
    request.Runtime = "CustomRuntime"
    request.Handler = "scf_bootstrap"
    request.Environment = environment
    request.VpcConfig = vpc
    response = scf.UpdateFunctionConfiguration(request)
    print(f"configured {FUNCTION} in {VPC_ID}/{SUBNET_ID}: {response.RequestId}")


def upload_code(scf, encoded):
    request = models.UpdateFunctionCodeRequest()
    request.FunctionName = FUNCTION
    request.Handler = "scf_bootstrap"
    request.ZipFile = encoded
    response = scf.UpdateFunctionCode(request)
    print(f"uploaded the archive to {FUNCTION}: {response.RequestId}")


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
    encoded = archive_field()
    scf = client()
    configure(scf, settings)
    upload_code(scf, encoded)
    settle(scf)
    print(json.dumps({"function": FUNCTION, "archive": ARCHIVE, "region": REGION, "vpc": VPC_ID}))


if __name__ == "__main__":
    main()