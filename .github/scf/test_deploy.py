import io
import json
import os
import shutil
import stat
import subprocess
import sys
import unittest
from contextlib import nullcontext, redirect_stdout
from dataclasses import replace
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from xml.etree import ElementTree

SCF_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCF_DIR.parent.parent
if str(SCF_DIR) not in sys.path:
    sys.path.insert(0, str(SCF_DIR))


class FakeModel(SimpleNamespace):
    def from_json_string(self, value):
        self.__dict__.update(vars(json.loads(value, object_hook=lambda fields: FakeModel(**fields))))

    def _serialize(self):
        return json.loads(json.dumps(self, default=vars))


def sdk_stubs():
    stubs = {}
    try:
        from qcloud_cos.cos_exception import CosServiceError
    except ModuleNotFoundError as failure:
        if failure.name != "qcloud_cos":
            raise

        class CosServiceError(Exception):
            def __init__(self, method, body, status):
                self.body = body
                self.status = status
                try:
                    self.error = ElementTree.fromstring(body)
                except ElementTree.ParseError:
                    self.error = ElementTree.Element("Error")
                super().__init__(self.error.findtext("Message", "Response Error Msg Is INVALID"))

            def get_status_code(self):
                return self.status

            def get_error_code(self):
                return self.error.findtext("Code", "Unknown")

            def get_error_msg(self):
                return self.error.findtext("Message")

            def get_request_id(self):
                return self.error.findtext("RequestId")

            def get_origin_msg(self):
                return self.body

        stubs["qcloud_cos"] = SimpleNamespace(CosConfig=None, CosS3Client=None)
        stubs["qcloud_cos.cos_exception"] = SimpleNamespace(
            CosClientError=type("CosClientError", (Exception,), {}),
            CosServiceError=CosServiceError,
        )

    try:
        from tencentcloud.scf.v20180416 import models
    except ModuleNotFoundError as failure:
        if failure.name not in {"tencentcloud", "tencentcloud.scf"}:
            raise

        class TencentCloudSDKException(Exception):
            def get_code(self):
                return self.args[0]

        model_names = (
            "Code", "CreateFunctionRequest", "CreateFunctionResponse",
            "CreateTriggerRequest", "DeleteTriggerRequest", "EipConfigIn",
            "Environment", "GetFunctionRequest", "GetFunctionResponse",
            "ListTriggersRequest", "ListTriggersResponse", "PublicNetConfigIn",
            "UpdateFunctionCodeRequest", "UpdateFunctionCodeResponse",
            "UpdateFunctionConfigurationRequest", "UpdateFunctionConfigurationResponse",
            "Variable", "VpcConfig",
        )
        models = SimpleNamespace(**{name: type(name, (FakeModel,), {}) for name in model_names})
        stubs["tencentcloud.common"] = SimpleNamespace(credential=None)
        stubs["tencentcloud.common.exception.tencent_cloud_sdk_exception"] = SimpleNamespace(
            TencentCloudSDKException=TencentCloudSDKException,
        )
        stubs["tencentcloud.common.profile.client_profile"] = SimpleNamespace(ClientProfile=None)
        stubs["tencentcloud.scf.v20180416"] = SimpleNamespace(models=models, scf_client=None)
    return stubs


SDK_STUBS = sdk_stubs()
with patch.dict(sys.modules, SDK_STUBS) if SDK_STUBS else nullcontext():
    import deploy

CosClientError = deploy.CosClientError
CosServiceError = deploy.CosServiceError
TencentCloudSDKException = deploy.TencentCloudSDKException
models = deploy.models


def make_cos_error(method, status, code, message, resource="/", request_id="req-1"):
    xml = (
        f"<Error><Code>{code}</Code><Message>{message}</Message>"
        f"<Resource>{resource}</Resource><RequestId>{request_id}</RequestId></Error>"
    )
    return CosServiceError(method, xml, status)


def make_get_function_response(
    *,
    status="Active",
    func_type="HTTP",
    runtime="CustomRuntime",
    handler="",
    namespace="default",
    status_desc="",
    status_reasons=None,
):
    payload = {
        "FunctionName": "shinona",
        "Namespace": namespace,
        "Type": func_type,
        "Runtime": runtime,
        "Handler": handler,
        "Status": status,
        "StatusDesc": status_desc,
        "StatusReasons": status_reasons or [],
        "RequestId": "req-get-1",
    }
    response = models.GetFunctionResponse()
    response.from_json_string(json.dumps(payload))
    return response


class FakeCosClient:
    def __init__(self, *, location=None, head_results=None, upload_outcomes=None):
        self.location = location if location is not None else {"LocationConstraint": ""}
        self.head_results = list(head_results or [])
        self.upload_outcomes = list(upload_outcomes or [])
        self.upload_calls = []
        self.head_calls = []
        self.location_calls = 0

    def get_bucket_location(self, Bucket):
        self.location_calls += 1
        if isinstance(self.location, Exception):
            raise self.location
        return self.location

    def head_object(self, Bucket, Key):
        self.head_calls.append((Bucket, Key))
        if not self.head_results:
            raise make_cos_error("HEAD", 404, "NoSuchKey", "not found", resource=f"/{Key}")
        outcome = self.head_results.pop(0)
        if isinstance(outcome, Exception):
            raise outcome
        return outcome

    def upload_file(
        self,
        Bucket,
        Key,
        LocalFilePath,
        PartSize=1,
        MAXThread=5,
        progress_callback=None,
        **kwargs,
    ):
        self.upload_calls.append(
            {
                "Bucket": Bucket,
                "Key": Key,
                "LocalFilePath": LocalFilePath,
                "PartSize": PartSize,
                "MAXThread": MAXThread,
            }
        )
        if self.upload_outcomes:
            outcome = self.upload_outcomes.pop(0)
            if isinstance(outcome, Exception):
                raise outcome
        total = os.path.getsize(LocalFilePath)
        if progress_callback is not None:
            progress_callback(total, total)
        return {"ETag": '"etag-1"'}


class FakeScfClient:
    def __init__(self, get_responses, *, trigger_pages=()):
        self.get_responses = list(get_responses)
        self.trigger_pages = list(trigger_pages)
        self.calls = []
        self.create_requests = []
        self.code_requests = []
        self.config_requests = []

    def GetFunction(self, request):
        self.calls.append(("GetFunction", request._serialize()))
        outcome = self.get_responses.pop(0) if len(self.get_responses) > 1 else self.get_responses[0]
        if isinstance(outcome, Exception):
            raise outcome
        return outcome

    def CreateFunction(self, request):
        self.calls.append(("CreateFunction", request._serialize()))
        self.create_requests.append(request)
        resp = models.CreateFunctionResponse()
        resp.from_json_string(json.dumps({"RequestId": "req-create-1"}))
        return resp

    def UpdateFunctionCode(self, request):
        self.calls.append(("UpdateFunctionCode", request._serialize()))
        self.code_requests.append(request)
        resp = models.UpdateFunctionCodeResponse()
        resp.from_json_string(json.dumps({"RequestId": "req-code-1"}))
        return resp

    def UpdateFunctionConfiguration(self, request):
        self.calls.append(("UpdateFunctionConfiguration", request._serialize()))
        self.config_requests.append(request)
        resp = models.UpdateFunctionConfigurationResponse()
        resp.from_json_string(json.dumps({"RequestId": "req-cfg-1"}))
        return resp

    def ListTriggers(self, request):
        self.calls.append(("ListTriggers", request._serialize()))
        triggers, total = self.trigger_pages.pop(0) if self.trigger_pages else ([], 0)
        response = models.ListTriggersResponse()
        response.from_json_string(json.dumps({"Triggers": triggers, "TotalCount": total}))
        return response

    def CreateTrigger(self, request):
        self.calls.append(("CreateTrigger", request._serialize()))

    def DeleteTrigger(self, request):
        self.calls.append(("DeleteTrigger", request._serialize()))


class DeployTests(unittest.TestCase):
    def setUp(self):
        tmp_base = REPO_ROOT / ".tmp"
        tmp_base.mkdir(parents=True, exist_ok=True)
        self.workdir = tmp_base / f"test-deploy-{self._testMethodName}"
        if self.workdir.exists():
            shutil.rmtree(self.workdir)
        self.workdir.mkdir(parents=True)
        self.archive_path = self.workdir / "shinona.zip"
        self.archive_path.write_bytes(b"PK\x03\x04test-archive-payload")
        self.env_path = self.workdir / "runtime.env"
        self.env_path.write_text(
            "SHINONA_DATABASE=mysql://user:pass@10.0.0.5:3306/shinona\n"
            "SHINONA_WEB_ORIGIN=https://shinona.example.com\n",
            encoding="utf-8",
        )

    def tearDown(self):
        if self.workdir.exists():
            shutil.rmtree(self.workdir)

    def base_env(self, **overrides):
        env = {
            "TENCENT_SECRET_ID": "sid",
            "TENCENT_SECRET_KEY": "skey",
            "SCF_REGION": "ap-guangzhou",
            "SCF_FUNCTION_NAME": "shinona",
            "SCF_ARCHIVE": str(self.archive_path),
            "SCF_COS_BUCKET": "build-artifacts-1305064538",
            "SCF_COS_REGION": "",
            "SCF_VPC_ID": "vpc-25umiwgx",
            "SCF_SUBNET_ID": "subnet-f45jyt7a",
            "TMPDIR": str(self.workdir),
        }
        env.update(overrides)
        return env

    @unittest.skipIf("qcloud_cos" in SDK_STUBS, "COS SDK is required to verify its URL generation")
    def test_cos_client_urls_with_real_cos_config(self):
        for accel_value in (None, "", "false", "FALSE"):
            overrides = {} if accel_value is None else {"SCF_COS_ACCELERATE": accel_value}
            cfg = deploy.load_config(self.base_env(**overrides))
            self.assertFalse(cfg.accelerate)
            client = deploy.cos_client(cfg)
            self.assertEqual(
                client._conf.uri(bucket="build-artifacts-1305064538", path="shinona/abc.zip"),
                "https://build-artifacts-1305064538.cos.ap-guangzhou.myqcloud.com/shinona/abc.zip",
            )

        cfg_accel = deploy.load_config(self.base_env(SCF_COS_ACCELERATE="true"))
        self.assertTrue(cfg_accel.accelerate)
        client_accel = deploy.cos_client(cfg_accel)
        self.assertEqual(
            client_accel._conf.uri(bucket="build-artifacts-1305064538", path="shinona/abc.zip"),
            "https://build-artifacts-1305064538.cos.accelerate.myqcloud.com/shinona/abc.zip",
        )

    def test_bucket_validation_and_scf_prefix_stripping(self):
        self.assertEqual(deploy.scf_bucket_name("build-artifacts-1305064538"), "build-artifacts")
        with self.assertRaises(SystemExit) as ctx:
            deploy.validate_cos_bucket("build-artifacts")
        self.assertIn("APPID", str(ctx.exception))

    def test_deploy_sequence_and_scf_sdk_serialization_for_http_function(self):
        cfg = deploy.load_config(self.base_env())
        archive_size = self.archive_path.stat().st_size
        digest = deploy.archive_digest(str(self.archive_path))
        cos = FakeCosClient(
            location={"LocationConstraint": "\n\t"},
            head_results=[
                CosServiceError("HEAD", "", 404),
                {"Content-Length": str(archive_size)},
            ],
        )
        scf = FakeScfClient(
            [
                make_get_function_response(status="Active", func_type="HTTP", handler="", namespace="default"),
                make_get_function_response(status="Updating", func_type="HTTP", handler="", namespace="default"),
                make_get_function_response(status="Active", func_type="HTTP", handler="", namespace="default"),
                make_get_function_response(status="Active", func_type="HTTP", handler="", namespace="default"),
            ]
        )
        out = io.StringIO()
        with redirect_stdout(out):
            summary = deploy.deploy(cfg, cos=cos, scf=scf, sleep=lambda _: None, grace_seconds=0)

        self.assertEqual(
            [name for name, _ in scf.calls],
            [
                "GetFunction",
                "UpdateFunctionCode",
                "GetFunction",
                "GetFunction",
                "UpdateFunctionConfiguration",
                "GetFunction",
            ],
        )

        code_payload = scf.code_requests[0]._serialize()
        self.assertEqual(code_payload["FunctionName"], "shinona")
        self.assertEqual(code_payload["Namespace"], "default")
        self.assertEqual(
            code_payload["Code"],
            {
                "CosBucketName": "build-artifacts",
                "CosObjectName": f"/shinona/{digest}.zip",
                "CosBucketRegion": "ap-guangzhou",
            },
        )
        self.assertNotIn("Handler", code_payload)
        self.assertNotIn("Ode", code_payload)
        self.assertNotIn("Andler", code_payload)

        cfg_payload = scf.config_requests[0]._serialize()
        self.assertEqual(cfg_payload["FunctionName"], "shinona")
        self.assertEqual(cfg_payload["Namespace"], "default")
        self.assertEqual(cfg_payload["MemorySize"], 64)
        self.assertEqual(
            cfg_payload["VpcConfig"],
            {"VpcId": "vpc-25umiwgx", "SubnetId": "subnet-f45jyt7a"},
        )
        self.assertEqual(
            cfg_payload["Environment"],
            {
                "Variables": [
                    {"Key": "SHINONA_DATABASE", "Value": "mysql://user:pass@10.0.0.5:3306/shinona"},
                    {"Key": "SHINONA_WEB_ORIGIN", "Value": "https://shinona.example.com"},
                    {"Key": "TZ", "Value": "Asia/Shanghai"},
                ]
            },
        )
        for forbidden in ("Code", "Ode", "Handler", "Andler", "Runtime"):
            self.assertNotIn(forbidden, cfg_payload)

        self.assertEqual(summary["action"], "updated")
        self.assertEqual(summary["namespace"], "default")
        self.assertEqual(summary["scf_bucket"], "build-artifacts")
        self.assertEqual(summary["object"], f"build-artifacts-1305064538/shinona/{digest}.zip")

    def test_deploy_creates_missing_http_function(self):
        cfg = deploy.load_config(self.base_env())
        archive_size = self.archive_path.stat().st_size
        digest = deploy.archive_digest(str(self.archive_path))
        cos = FakeCosClient(
            location={"LocationConstraint": ""},
            head_results=[{"Content-Length": str(archive_size)}],
        )
        scf = FakeScfClient(
            [
                TencentCloudSDKException("ResourceNotFound.Function", "not found", "req-nf"),
                make_get_function_response(status="Creating", func_type="HTTP", handler="", namespace="default"),
                make_get_function_response(status="Active", func_type="HTTP", handler="", namespace="default"),
            ]
        )
        with redirect_stdout(io.StringIO()):
            summary = deploy.deploy(cfg, cos=cos, scf=scf, sleep=lambda _: None, grace_seconds=0)

        self.assertEqual(
            [name for name, _ in scf.calls],
            ["GetFunction", "CreateFunction", "GetFunction", "GetFunction"],
        )
        self.assertEqual(scf.code_requests, [])
        self.assertEqual(scf.config_requests, [])

        payload = scf.create_requests[0]._serialize()
        self.assertEqual(payload["FunctionName"], "shinona")
        self.assertEqual(payload["Namespace"], "default")
        self.assertEqual(payload["Type"], "HTTP")
        self.assertEqual(payload["Runtime"], "Go1")
        self.assertEqual(payload["MemorySize"], 64)
        self.assertEqual(payload["Timeout"], 300)
        self.assertEqual(
            payload["Code"],
            {
                "CosBucketName": "build-artifacts",
                "CosObjectName": f"/shinona/{digest}.zip",
                "CosBucketRegion": "ap-guangzhou",
            },
        )
        self.assertEqual(
            payload["VpcConfig"],
            {"VpcId": "vpc-25umiwgx", "SubnetId": "subnet-f45jyt7a"},
        )
        self.assertEqual(
            payload["PublicNetConfig"],
            {"PublicNetStatus": "ENABLE", "EipConfig": {"EipStatus": "DISABLE"}},
        )
        self.assertEqual(
            payload["Environment"],
            {
                "Variables": [
                    {"Key": "SHINONA_DATABASE", "Value": "mysql://user:pass@10.0.0.5:3306/shinona"},
                    {"Key": "SHINONA_WEB_ORIGIN", "Value": "https://shinona.example.com"},
                    {"Key": "TZ", "Value": "Asia/Shanghai"},
                ]
            },
        )
        for forbidden in ("Handler", "Ode", "Andler"):
            self.assertNotIn(forbidden, payload)
        self.assertEqual(summary["action"], "created")
        self.assertEqual(summary["namespace"], "default")

    def test_dual_deploy_creates_both_functions_from_one_upload(self):
        credentials = {
            "TENCENTCLOUD_SECRET_ID": "ci-id",
            "TENCENTCLOUD_SECRET_KEY": "ci-secret",
            "TENCENTCLOUD_SESSIONTOKEN": "ci-token",
            "TENCENTCLOUD_SECRETID": "sdk-id",
            "TENCENTCLOUD_SECRETKEY": "sdk-secret",
        }
        runtime_vars = (
            self.env_path.read_text(encoding="utf-8")
            + "SHINONA_ROLE=all\n"
            + "SHINONA_SCF_STEP_FUNCTION=old-step\n"
            + "SHINONA_SCF_NAMESPACE=\n"
            + "SHINONA_SCF_REGION=ap-shanghai\n"
            + "SHINONA_SCF_SECRET_ID=runtime-id\n"
            + "TENCENT_SECRET_KEY=ci-secret\n"
            + "TENCENTCLOUD_SECRETKEY=sdk-secret\n"
        )
        self.env_path.unlink()
        env = self.base_env(
            **credentials,
            SCF_DEPLOY_VARS=runtime_vars,
            SCF_FUNCTION_NAME="api-fn",
            SCF_STEP_FUNCTION_NAME=" step-fn ",
            SCF_NAMESPACE="prod",
            SCF_MEMORY_SIZE="512",
            SCF_TIMEOUT="120",
            SCF_STEP_MEMORY_SIZE="768",
            SCF_STEP_TIMEOUT="600",
            SCF_SWEEP_CRON=" 0 */5 * * * * * ",
        )
        cos = FakeCosClient(head_results=[
            CosServiceError("HEAD", "", 404),
            {"Content-Length": str(self.archive_path.stat().st_size)},
        ])
        missing = TencentCloudSDKException("ResourceNotFound.Function", "not found", "req-nf")
        scf = FakeScfClient([
            missing,
            make_get_function_response(func_type="Event", handler="bootstrap", namespace="prod"),
            missing,
            make_get_function_response(namespace="prod"),
        ])
        with patch.dict(os.environ, env, clear=True), redirect_stdout(io.StringIO()):
            summary = deploy.deploy(deploy.load_config(), cos=cos, scf=scf, sleep=lambda _: None, grace_seconds=0)

        self.assertEqual(len(cos.upload_calls), 1)
        self.assertEqual(cos.location_calls, 1)
        self.assertEqual(len(scf.create_requests), 2)
        step_request, api_request = scf.create_requests
        self.assertIs(step_request.Code, api_request.Code)
        step = step_request._serialize()
        api = api_request._serialize()
        self.assertEqual((api["FunctionName"], api["Type"], api["Runtime"]), ("api-fn", "HTTP", "Go1"))
        self.assertNotIn("Handler", api)
        self.assertEqual((api["MemorySize"], api["Timeout"]), (512, 120))
        self.assertEqual((step["FunctionName"], step["Type"]), ("step-fn", "Event"))
        self.assertEqual((step["Runtime"], step["Handler"]), ("CustomRuntime", "bootstrap"))
        self.assertEqual((step["MemorySize"], step["Timeout"]), (768, 600))

        for function, role in ((api, "api"), (step, "step")):
            self.assertEqual(function["Namespace"], "prod")
            self.assertEqual(function["VpcConfig"], {"VpcId": env["SCF_VPC_ID"], "SubnetId": env["SCF_SUBNET_ID"]})
            self.assertEqual(function["PublicNetConfig"]["PublicNetStatus"], "ENABLE")
            self.assertEqual(function["Code"]["CosObjectName"], "/" + cos.upload_calls[0]["Key"])
            settings = {item["Key"]: item["Value"] for item in function["Environment"]["Variables"]}
            self.assertEqual(settings["SHINONA_ROLE"], role)
            self.assertEqual(settings["SHINONA_SCF_STEP_FUNCTION"], "step-fn")
            self.assertEqual(settings["SHINONA_SCF_NAMESPACE"], "prod")
            self.assertEqual(settings["SHINONA_SCF_REGION"], "ap-shanghai")
            self.assertEqual(settings["SHINONA_SCF_SECRET_ID"], "runtime-id")
            for key in (*credentials, "TENCENT_SECRET_ID", "TENCENT_SECRET_KEY"):
                self.assertNotIn(key, settings)

        self.assertEqual(scf.calls[3], ("ListTriggers", {"FunctionName": "step-fn", "Namespace": "prod"}))
        self.assertEqual(scf.calls[4][0], "CreateTrigger")
        self.assertEqual(scf.calls[4][1]["TriggerDesc"], "0 */5 * * * * *")
        self.assertEqual(summary["action"], "created")
        self.assertEqual(summary["step_function"], "step-fn")
        self.assertEqual(summary["step_action"], "created")

    def test_dual_deploy_updates_existing_step_function(self):
        cfg = deploy.load_config(self.base_env(
            SCF_FUNCTION_NAME="api-fn",
            SCF_STEP_FUNCTION_NAME="step-fn",
            SCF_NAMESPACE="prod",
            SCF_STEP_MEMORY_SIZE="384",
            SCF_STEP_TIMEOUT="200",
            SCF_DEPLOY_VARS=self.env_path.read_text(encoding="utf-8") + "SHINONA_SCF_NAMESPACE=override\n",
        ))
        cos = FakeCosClient(head_results=[{"Content-Length": str(self.archive_path.stat().st_size)}])
        step = make_get_function_response(func_type="Event", handler="old.handler", namespace="prod")
        api = make_get_function_response(namespace="prod")
        scf = FakeScfClient([step, step, step, api, api, api])
        with redirect_stdout(io.StringIO()):
            summary = deploy.deploy(cfg, cos=cos, scf=scf, sleep=lambda _: None, grace_seconds=0)

        self.assertEqual(scf.create_requests, [])
        self.assertEqual([name for name, _ in scf.calls], [
            "GetFunction", "UpdateFunctionCode", "GetFunction", "UpdateFunctionConfiguration", "GetFunction",
        ] * 2)
        step_code, api_code = scf.code_requests
        self.assertIs(step_code.Code, api_code.Code)
        self.assertEqual(step_code._serialize()["Handler"], "bootstrap")
        self.assertNotIn("Handler", api_code._serialize())

        step_config = scf.config_requests[0]._serialize()
        self.assertEqual(step_config["FunctionName"], "step-fn")
        self.assertEqual(step_config["Namespace"], "prod")
        self.assertEqual((step_config["MemorySize"], step_config["Timeout"]), (384, 200))
        self.assertEqual(step_config["PublicNetConfig"]["PublicNetStatus"], "ENABLE")
        self.assertNotIn("Runtime", step_config)
        self.assertNotIn("Type", step_config)
        for request, role in zip(scf.config_requests, ("step", "api")):
            settings = {item.Key: item.Value for item in request.Environment.Variables}
            self.assertEqual(settings["SHINONA_ROLE"], role)
            self.assertEqual(settings["SHINONA_SCF_NAMESPACE"], "override")
            self.assertEqual(settings["SHINONA_SCF_REGION"], "ap-guangzhou")
        self.assertEqual(summary["step_action"], "updated")

    def test_step_settings_defaults_and_validation(self):
        cfg = deploy.load_config(self.base_env(SCF_STEP_FUNCTION_NAME="step-fn"))
        self.assertEqual((cfg.step_memory_size, cfg.step_timeout, cfg.sweep_cron), (256, 300, ""))
        cfg = deploy.load_config(self.base_env(SCF_STEP_FUNCTION_NAME=" ", SCF_STEP_TIMEOUT="invalid"))
        self.assertEqual(cfg.step_function, "")
        for name, value in (
            ("SCF_STEP_MEMORY_SIZE", "0"),
            ("SCF_STEP_MEMORY_SIZE", "abc"),
            ("SCF_STEP_TIMEOUT", "0"),
            ("SCF_STEP_TIMEOUT", "901"),
            ("SCF_STEP_TIMEOUT", "abc"),
            ("SCF_STEP_FUNCTION_NAME", " shinona "),
        ):
            with self.subTest(name=name, value=value), self.assertRaisesRegex(SystemExit, name):
                env = self.base_env(SCF_STEP_FUNCTION_NAME="step-fn")
                env[name] = value
                deploy.load_config(env)

    def test_dual_deploy_rejects_incompatible_step_function(self):
        cfg = deploy.load_config(self.base_env(SCF_STEP_FUNCTION_NAME="step-fn"))
        size = str(self.archive_path.stat().st_size)
        for function_type, runtime, expected in (
            ("HTTP", "CustomRuntime", "must be an Event function"),
            ("Event", "Go1", "must use CustomRuntime"),
        ):
            with self.subTest(function_type=function_type, runtime=runtime):
                cos = FakeCosClient(head_results=[{"Content-Length": size}])
                scf = FakeScfClient([make_get_function_response(func_type=function_type, runtime=runtime)])
                with redirect_stdout(io.StringIO()), self.assertRaisesRegex(SystemExit, expected):
                    deploy.deploy(cfg, cos=cos, scf=scf, sleep=lambda _: None, grace_seconds=0)
                self.assertEqual([name for name, _ in scf.calls], ["GetFunction"])

    def test_sweep_trigger_reconciliation(self):
        cron = "0 */5 * * * * *"
        cfg = deploy.load_config(self.base_env(SCF_FUNCTION_NAME="step-fn", SCF_NAMESPACE="prod"))
        cfg = replace(cfg, sweep_cron=cron)
        target = {"FunctionName": "step-fn", "Namespace": "prod"}
        matching = {
            "TriggerName": "shinona-step-sweep",
            "Type": "timer",
            "Qualifier": "$LATEST",
            "TriggerDesc": cron,
            "CustomArgument": '{"action":"sweep"}',
            "Enable": 1,
        }
        create = ("CreateTrigger", {**target, **matching, "Enable": "OPEN"})
        list_triggers = ("ListTriggers", target)
        unrelated = dict(matching, Type="cos")
        for pages, expected in (
            ([([unrelated], 1)], [list_triggers, create]),
            ([([matching], 1)], [list_triggers]),
            ([([unrelated], 2), ([matching], 2)], [list_triggers, ("ListTriggers", {**target, "Offset": 1})]),
        ):
            with self.subTest(pages=pages):
                scf = FakeScfClient([], trigger_pages=pages)
                deploy.reconcile_sweep_trigger(scf, cfg)
                self.assertEqual(scf.calls, expected)

        for change in (
            {"TriggerDesc": "0 */10 * * * * *"},
            {"CustomArgument": ""},
            {"Qualifier": "$DEFAULT"},
            {"Enable": 0},
        ):
            with self.subTest(change=change):
                trigger = {**matching, **change}
                scf = FakeScfClient([], trigger_pages=[([trigger], 1)])
                deploy.reconcile_sweep_trigger(scf, cfg)
                self.assertEqual(scf.calls, [
                    list_triggers,
                    ("DeleteTrigger", {
                        **target,
                        "TriggerName": trigger["TriggerName"],
                        "Type": "timer",
                        "Qualifier": trigger["Qualifier"],
                    }),
                    create,
                ])

    def test_deploy_propagates_non_notfound_scf_error(self):
        cfg = deploy.load_config(self.base_env())
        archive_size = self.archive_path.stat().st_size
        cos = FakeCosClient(
            location={"LocationConstraint": ""},
            head_results=[{"Content-Length": str(archive_size)}],
        )
        scf = FakeScfClient(
            [TencentCloudSDKException("AuthFailure.SignatureFailure", "bad sig", "req-auth")]
        )
        with redirect_stdout(io.StringIO()):
            with self.assertRaises(TencentCloudSDKException) as ctx:
                deploy.deploy(cfg, cos=cos, scf=scf, sleep=lambda _: None, grace_seconds=0)
        self.assertEqual(ctx.exception.get_code(), "AuthFailure.SignatureFailure")
        self.assertEqual(scf.create_requests, [])

    def test_optional_creation_config_validation(self):
        default_cfg = deploy.load_config(self.base_env())
        self.assertEqual(default_cfg.namespace, "default")
        self.assertEqual(default_cfg.runtime, "Go1")
        self.assertEqual(default_cfg.memory_size, 64)
        self.assertEqual(default_cfg.timeout, 300)

        custom_cfg = deploy.load_config(
            self.base_env(
                SCF_NAMESPACE="prod",
                SCF_RUNTIME="Nodejs18.15",
                SCF_MEMORY_SIZE="1024",
                SCF_TIMEOUT="60",
            )
        )
        self.assertEqual(custom_cfg.namespace, "prod")
        self.assertEqual(custom_cfg.runtime, "Nodejs18.15")
        self.assertEqual(custom_cfg.memory_size, 1024)
        self.assertEqual(custom_cfg.timeout, 60)

        scf = FakeScfClient([make_get_function_response(status="Active")])
        settings = {"SHINONA_DATABASE": "mysql://x", "SHINONA_WEB_ORIGIN": "https://x"}
        with redirect_stdout(io.StringIO()):
            deploy.create_function(scf, custom_cfg, settings, deploy.build_code(custom_cfg, "shinona/abc.zip"))
            deploy.update_configuration(scf, custom_cfg, settings, make_get_function_response(status="Active", namespace="prod"))
        self.assertEqual(scf.create_requests[0]._serialize()["Runtime"], "Nodejs18.15")
        self.assertEqual(scf.create_requests[0]._serialize()["Namespace"], "prod")
        self.assertEqual(scf.create_requests[0]._serialize()["MemorySize"], 1024)
        self.assertEqual(scf.config_requests[0]._serialize()["MemorySize"], 1024)
        self.assertEqual(scf.config_requests[0]._serialize()["Timeout"], 60)
        self.assertEqual(scf.config_requests[0]._serialize()["Namespace"], "prod")

        min_mem_cfg = deploy.load_config(self.base_env(SCF_MEMORY_SIZE="64"))
        self.assertEqual(min_mem_cfg.memory_size, 64)
        large_mem_cfg = deploy.load_config(self.base_env(SCF_MEMORY_SIZE="512"))
        self.assertEqual(large_mem_cfg.memory_size, 512)

        for bad_mem in ("100", "4096", "abc"):
            with self.assertRaises(SystemExit):
                deploy.load_config(self.base_env(SCF_MEMORY_SIZE=bad_mem))

        for bad_timeout in ("0", "901", "xyz"):
            with self.assertRaises(SystemExit):
                deploy.load_config(self.base_env(SCF_TIMEOUT=bad_timeout))

    def test_event_function_preserves_handler(self):
        cfg = deploy.load_config(self.base_env())
        scf = FakeScfClient([make_get_function_response(status="Active", func_type="Event", handler="index.main")])
        current = make_get_function_response(status="Active", func_type="Event", handler="index.main", namespace="prod")
        out = io.StringIO()
        with redirect_stdout(out):
            deploy.update_code(scf, cfg, deploy.build_code(cfg, "shinona/abc.zip"), current)
        payload = scf.code_requests[0]._serialize()
        self.assertEqual(payload["Handler"], "index.main")
        self.assertEqual(payload["Namespace"], "prod")

    def test_settle_failure_and_wait_for_idle_recovery(self):
        cfg = deploy.load_config(self.base_env())
        failed = make_get_function_response(
            status="UpdateFailed",
            status_desc="code pull failed",
            status_reasons=[{"ErrorCode": "E1", "ErrorMessage": "bad zip"}],
        )
        scf_fail = FakeScfClient([failed])
        with redirect_stdout(io.StringIO()):
            with self.assertRaises(SystemExit) as ctx:
                deploy.settle(scf_fail, cfg, sleep=lambda _: None, grace_seconds=0)
        self.assertIn("UpdateFailed", str(ctx.exception))
        self.assertIn("code pull failed", str(ctx.exception))
        self.assertIn("E1: bad zip", str(ctx.exception))

        scf_recover = FakeScfClient([failed])
        buf = io.StringIO()
        with redirect_stdout(buf):
            recovered = deploy.wait_for_idle(scf_recover, cfg, sleep=lambda _: None)
        self.assertEqual(recovered.Status, "UpdateFailed")
        self.assertIn("attempting recovery", buf.getvalue())

        scf_create_failed = FakeScfClient([make_get_function_response(status="CreateFailed", status_desc="bad vpc")])
        with redirect_stdout(io.StringIO()):
            with self.assertRaises(SystemExit) as ctx2:
                deploy.wait_for_idle(scf_create_failed, cfg, sleep=lambda _: None)
        self.assertIn("CreateFailed", str(ctx2.exception))

    def test_upload_skips_when_digest_already_matches(self):
        cfg = deploy.load_config(self.base_env())
        size = self.archive_path.stat().st_size
        cos = FakeCosClient(head_results=[{"Content-Length": str(size)}])
        out = io.StringIO()
        with redirect_stdout(out):
            key = deploy.upload(cos, cfg, "deadbeef", sleep=lambda _: None)
        self.assertEqual(key, "shinona/deadbeef.zip")
        self.assertEqual(cos.upload_calls, [])
        self.assertIn("already present", out.getvalue())

    def test_upload_retries_transient_errors_and_stops_on_non_retryable(self):
        cfg = deploy.load_config(self.base_env())
        size = self.archive_path.stat().st_size
        slow_err = make_cos_error("PUT", 400, "UserNetworkTooSlow", "slow", request_id="r1")
        cos_retry = FakeCosClient(
            head_results=[
                CosServiceError("HEAD", "", 404),
                {"Content-Length": str(size)},
            ],
            upload_outcomes=[
                CosClientError("some upload_part fail after max_retry"),
                slow_err,
            ],
        )
        sleeps = []
        with redirect_stdout(io.StringIO()):
            key = deploy.upload(cos_retry, cfg, "deadbeef", sleep=sleeps.append)
        self.assertEqual(key, "shinona/deadbeef.zip")
        self.assertEqual(len(cos_retry.upload_calls), 3)
        self.assertEqual(sleeps, [5, 10])

        accel_err = make_cos_error("PUT", 400, "BucketAccelerateNotEnabled", "disabled", request_id="r2")
        cos_non_retryable = FakeCosClient(
            head_results=[CosServiceError("HEAD", "", 404)],
            upload_outcomes=[accel_err],
        )
        with redirect_stdout(io.StringIO()):
            with self.assertRaises(SystemExit) as ctx:
                deploy.upload(cos_non_retryable, cfg, "deadbeef", sleep=lambda _: None)
        self.assertEqual(len(cos_non_retryable.upload_calls), 1)
        self.assertIn("BucketAccelerateNotEnabled", str(ctx.exception))
        self.assertIn("SCF_COS_ACCELERATE=false", str(ctx.exception))

        no_bucket_err = make_cos_error("GET", 404, "NoSuchBucket", "missing", request_id="r3")
        cos_no_bucket = FakeCosClient(location=no_bucket_err)
        with redirect_stdout(io.StringIO()):
            with self.assertRaises(SystemExit) as ctx2:
                deploy.bucket_region(cos_no_bucket, cfg)
        self.assertIn("NoSuchBucket", str(ctx2.exception))

    def test_format_cos_error_surfaces_invalid_body_snippet(self):
        err = CosServiceError("PUT", "<html><body>502 Bad Gateway</body></html>", 502)
        formatted = deploy.format_cos_error(err)
        self.assertIn("HTTP 502", formatted)
        self.assertIn("502 Bad Gateway", formatted)

    def test_bucket_region_branches(self):
        cfg = deploy.load_config(self.base_env())
        out = io.StringIO()
        with redirect_stdout(out):
            deploy.bucket_region(FakeCosClient(location={"LocationConstraint": "ap-guangzhou"}), cfg)
            deploy.bucket_region(FakeCosClient(location={"LocationConstraint": " \n\t "}), cfg)
            deploy.bucket_region(FakeCosClient(location=CosClientError("network timeout")), cfg)
        self.assertIn("answers from ap-guangzhou", out.getvalue())
        self.assertIn("default region ap-guangzhou", out.getvalue())
        self.assertIn("cannot read the region", out.getvalue())

        with self.assertRaises(SystemExit) as ctx:
            deploy.bucket_region(FakeCosClient(location={"LocationConstraint": "ap-shanghai"}), cfg)
        self.assertIn("ap-shanghai", str(ctx.exception))

    def test_runtime_environment_parsing_and_validation(self):
        self.env_path.write_text(
            "# comment\n"
            "\n"
            "  SHINONA_DATABASE  =mysql://user:pass@10.0.0.5:3306/shinona\n"
            "SHINONA_WEB_ORIGIN=https://shinona.example.com\n"
            "OPTIONAL_EMPTY=\n"
            "OPTIONAL_SET=value=with=equals\n",
            encoding="utf-8",
        )
        parsed = deploy.runtime_environment(str(self.env_path))
        self.assertEqual(
            parsed,
            {
                "SHINONA_DATABASE": "mysql://user:pass@10.0.0.5:3306/shinona",
                "SHINONA_WEB_ORIGIN": "https://shinona.example.com",
                "OPTIONAL_SET": "value=with=equals",
                "TZ": "Asia/Shanghai",
            },
        )

        self.env_path.write_text(
            "SHINONA_DATABASE=mysql://user:pass@10.0.0.5:3306/shinona\n"
            "SHINONA_WEB_ORIGIN=https://shinona.example.com\n"
            "TZ=UTC\n",
            encoding="utf-8",
        )
        overridden = deploy.runtime_environment(str(self.env_path))
        self.assertEqual(overridden["TZ"], "UTC")

        self.env_path.write_text("SHINONA_DATABASE=postgres://x\nSHINONA_WEB_ORIGIN=https://x\n", encoding="utf-8")
        with self.assertRaises(SystemExit):
            deploy.runtime_environment(str(self.env_path))

        self.env_path.write_text("SHINONA_DATABASE=mysql://x\nSHINONA_WEB_ORIGIN=\n", encoding="utf-8")
        with self.assertRaises(SystemExit):
            deploy.runtime_environment(str(self.env_path))

    def test_scf_bootstrap_defaults_listen_address(self):
        bootstrap = self.workdir / "scf_bootstrap"
        shutil.copy2(SCF_DIR / "scf_bootstrap", bootstrap)
        bootstrap.chmod(bootstrap.stat().st_mode | stat.S_IXUSR)

        fake_bin = self.workdir / "shinona"
        fake_bin.write_text("#!/bin/sh\nprintf '%s|%s\\n' \"$SHINONA_ADDR\" \"$PWD\"\n", encoding="utf-8")
        fake_bin.chmod(fake_bin.stat().st_mode | stat.S_IXUSR)

        clean_env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin")}
        res_default = subprocess.run([str(bootstrap)], capture_output=True, text=True, check=True, env=clean_env)
        addr, cwd = res_default.stdout.strip().split("|", 1)
        self.assertEqual(addr, "0.0.0.0:9000")
        self.assertEqual(Path(cwd).resolve(), self.workdir.resolve())

        override_env = dict(clean_env, SHINONA_ADDR="127.0.0.1:9999")
        res_override = subprocess.run([str(bootstrap)], capture_output=True, text=True, check=True, env=override_env)
        addr2, _ = res_override.stdout.strip().split("|", 1)
        self.assertEqual(addr2, "127.0.0.1:9999")

    def test_event_bootstrap_starts_step_runtime(self):
        bootstrap = self.workdir / "bootstrap"
        shutil.copy2(SCF_DIR / "bootstrap", bootstrap)
        fake_bin = self.workdir / "shinona"
        fake_bin.write_text("#!/bin/sh\nprintf '%s|%s\\n' \"$1\" \"$PWD\"\n", encoding="utf-8")
        fake_bin.chmod(0o755)

        result = subprocess.run([str(bootstrap)], capture_output=True, text=True, check=True)
        command, cwd = result.stdout.strip().split("|", 1)
        self.assertEqual(command, "scf-step")
        self.assertEqual(Path(cwd).resolve(), self.workdir.resolve())


if __name__ == "__main__":
    unittest.main()
