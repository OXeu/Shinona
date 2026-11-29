#!/usr/bin/env python3
"""Update the Tencent function to a published image and wait for it to settle."""

import json
import os
import sys
import time

from tencentcloud.common import credential
from tencentcloud.common.exception.tencent_cloud_sdk_exception import TencentCloudSDKException
from tencentcloud.common.profile.client_profile import ClientProfile
from tencentcloud.common.profile.http_profile import HttpProfile
from tencentcloud.scf.v20180416 import scf_client, models

REGION = os.environ["SCF_REGION"]
FUNCTION = os.environ["SCF_FUNCTION_NAME"]
IMAGE = os.environ["SCF_IMAGE"]
ENVIRONMENT_FILE = os.path.join(os.environ.get("TMPDIR", ".tmp"), "runtime.env")
SETTLE_SECONDS = 300
POLL_SECONDS = 10


def client():
    profile = ClientProfile()
    profile.httpProfile.endpoint = "scf.tencentcloudapi.com"
    credentials = credential.Credential(os.environ["TENCENT_SECRET_ID"], os.environ["TENCENT_SECRET_KEY"])
    return scf_client.ScfClient(credentials, REGION, profile)


def runtime_environment():
    with open(ENVIRONMENT_FILE, encoding="utf-8") as handle:
        pairs = []
        for line in handle:
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            key, value = line.split("=", 1)
            pairs.append({"Key": key, "Value": value})
    return pairs


def update(scf):
    request = models.UpdateFunctionConfigurationRequest()
    request.FunctionName = FUNCTION
    request.Runtime = "CustomImage"
    request.Handler = ""
    request.Code = models.Code(ImageConfig=models.ImageConfig(ImageType="personal", ImageUri=IMAGE))
    request.Environment = models.Environment(Variables=runtime_environment())
    response = scf.UpdateFunctionConfiguration(request)
    print(f"updated {FUNCTION} to {IMAGE}: {response.RequestId}")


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
    scf = client()
    update(scf)
    settle(scf)
    print(json.dumps({"function": FUNCTION, "image": IMAGE, "region": REGION}))


if __name__ == "__main__":
    main()