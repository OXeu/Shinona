#!/usr/bin/env python3
"""Point the Tencent function at a published image and wait for it to settle."""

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
IMAGE = os.environ["SCF_IMAGE"]
VPC_ID = os.environ["SCF_VPC_ID"]
SUBNET_ID = os.environ["SCF_SUBNET_ID"]
ENVIRONMENT_FILE = os.path.join(os.environ.get("TMPDIR", ".tmp"), "runtime.env")
SETTLE_SECONDS = 300
POLL_SECONDS = 10
IMAGE_PORT = 9000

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


def image_config():
    config = models.ImageConfig()
    config.ImageType = "personal"
    config.ImageUri = IMAGE
    config.ImagePort = IMAGE_PORT
    return config


def update(scf, settings):
    code = models.Code()
    code.ImageConfig = image_config()
    variables = []
    for key, value in settings.items():
        variable = models.Variable()
        variable.Key = key
        variable.Value = value
        variables.append(variable)
    environment = models.Environment()
    environment.Variables = variables
    vpc = models.VpcConfig()
    vpc.VpcId = VPC_ID
    vpc.SubnetId = SUBNET_ID
    request = models.UpdateFunctionConfigurationRequest()
    request.FunctionName = FUNCTION
    request.Runtime = "CustomImage"
    request.Handler = ""
    request.Code = code
    request.Environment = environment
    request.VpcConfig = vpc
    response = scf.UpdateFunctionConfiguration(request)
    print(f"updated {FUNCTION} to {IMAGE} in {VPC_ID}/{SUBNET_ID}: {response.RequestId}")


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
    scf = client()
    update(scf, settings)
    settle(scf)
    print(json.dumps({"function": FUNCTION, "image": IMAGE, "region": REGION, "vpc": VPC_ID}))


if __name__ == "__main__":
    main()