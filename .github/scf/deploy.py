#!/usr/bin/env python3
"""Upload the shared archive to COS and deploy the Tencent SCF functions."""

from dataclasses import dataclass, field, replace
import hashlib
import json
import logging
import os
import re
import sys
import threading
import time

from qcloud_cos import CosConfig, CosS3Client
from qcloud_cos.cos_exception import CosClientError, CosServiceError
from tencentcloud.common import credential
from tencentcloud.common.exception.tencent_cloud_sdk_exception import TencentCloudSDKException
from tencentcloud.common.profile.client_profile import ClientProfile
from tencentcloud.scf.v20180416 import models, scf_client

SETTLE_SECONDS = 300
POLL_SECONDS = 5
SETTLE_GRACE_SECONDS = 2

DEFAULT_NAMESPACE = "default"
DEFAULT_RUNTIME = "Go1"
DEFAULT_MEMORY_SIZE = 64
DEFAULT_TIMEOUT = 300
DEFAULT_TIMEZONE = "Asia/Shanghai"
DEFAULT_STEP_MEMORY_SIZE = 256
STEP_RUNTIME = "CustomRuntime"
STEP_HANDLER = "bootstrap"
SWEEP_TRIGGER_NAME = "shinona-step-sweep"
SWEEP_TRIGGER_QUALIFIER = "$LATEST"
SWEEP_TRIGGER_ARGUMENT = '{"action":"sweep"}'

UPLOAD_PART_MIB = 1
UPLOAD_THREADS = 2
UPLOAD_TIMEOUT_SECONDS = 90
UPLOAD_RETRIES_PER_PART = 5
UPLOAD_ATTEMPTS = 6
PROGRESS_STEP_BYTES = 2 << 20
ACCELERATE_ENDPOINT = "cos.accelerate.myqcloud.com"

NON_RETRYABLE_COS_CODES = frozenset({
    "NoSuchBucket",
    "BucketAccelerateNotEnabled",
    "AccessDenied",
    "InvalidAccessKeyId",
    "SignatureDoesNotMatch",
    "InvalidBucketName",
})

FUNCTION_NOT_FOUND_CODES = frozenset({
    "ResourceNotFound.Function",
    "ResourceNotFound.FunctionName",
})
PENDING_STATUSES = frozenset({"Creating", "Updating", "Publishing", "Deleting"})
FAILED_STATUSES = frozenset({"CreateFailed", "UpdateFailed", "DeleteFailed", "PublishFailed"})

# The function keeps its data in MySQL, so a runtime environment without a
# MySQL URL would deploy a function that cannot open the store.
REQUIRED_KEYS = ("SHINONA_DATABASE", "SHINONA_WEB_ORIGIN")
DATABASE_SCHEMES = ("mysql://",)
DEPLOY_CREDENTIAL_KEYS = frozenset({
    "TENCENTSECRETID",
    "TENCENTSECRETKEY",
    "TENCENTSESSIONTOKEN",
    "TENCENTCLOUDSECRETID",
    "TENCENTCLOUDSECRETKEY",
    "TENCENTCLOUDSESSIONTOKEN",
})

BUCKET_WITH_APPID_RE = re.compile(r"^[a-z0-9][a-z0-9-]*-\d+$")
TRAILING_APPID_RE = re.compile(r"-\d+$")


@dataclass(frozen=True)
class Config:
    secret_id: str
    secret_key: str
    region: str
    function: str
    archive: str
    bucket: str
    bucket_region: str
    accelerate: bool
    vpc_id: str
    subnet_id: str
    environment_file: str
    namespace: str = DEFAULT_NAMESPACE
    runtime: str = DEFAULT_RUNTIME
    memory_size: int = DEFAULT_MEMORY_SIZE
    timeout: int = DEFAULT_TIMEOUT
    function_type: str = "HTTP"
    handler: str = ""
    step_function: str = ""
    step_memory_size: int = DEFAULT_STEP_MEMORY_SIZE
    step_timeout: int = DEFAULT_TIMEOUT
    sweep_cron: str = ""
    deploy_vars: str = field(default="", repr=False)


def validate_cos_bucket(bucket: str) -> str:
    """Ensure SCF_COS_BUCKET includes the -<APPID> suffix required by COS."""
    if not BUCKET_WITH_APPID_RE.fullmatch(bucket):
        sys.exit(
            f"SCF_COS_BUCKET must include the -<APPID> suffix, "
            f"e.g. build-artifacts-1250000000, not {bucket!r}"
        )
    return bucket


def scf_bucket_name(bucket: str) -> str:
    """Return the custom bucket prefix without -<APPID> for SCF APIs."""
    return TRAILING_APPID_RE.sub("", bucket)


def parse_memory_size(raw: str) -> int:
    """Validate optional SCF_MEMORY_SIZE (64 or 128..3072 in steps of 128)."""
    if not raw:
        return DEFAULT_MEMORY_SIZE
    try:
        value = int(raw)
    except ValueError:
        sys.exit(f"SCF_MEMORY_SIZE must be an integer, not {raw!r}")
    if value != 64 and not (128 <= value <= 3072 and value % 128 == 0):
        sys.exit(
            f"SCF_MEMORY_SIZE must be 64 or a multiple of 128 between 128 and 3072, not {value}"
        )
    return value


def parse_timeout(raw: str, variable: str = "SCF_TIMEOUT") -> int:
    """Validate an optional SCF execution timeout (1..900 seconds)."""
    if not raw:
        return DEFAULT_TIMEOUT
    try:
        value = int(raw)
    except ValueError:
        sys.exit(f"{variable} must be an integer, not {raw!r}")
    if not 1 <= value <= 900:
        sys.exit(f"{variable} must be between 1 and 900 seconds, not {value}")
    return value


def parse_step_memory_size(raw: str) -> int:
    if not raw:
        return DEFAULT_STEP_MEMORY_SIZE
    try:
        value = int(raw)
    except ValueError:
        sys.exit(f"SCF_STEP_MEMORY_SIZE must be an integer, not {raw!r}")
    if value <= 0:
        sys.exit(f"SCF_STEP_MEMORY_SIZE must be positive, not {value}")
    return value


def load_config(environ=None) -> Config:
    """Load deployment configuration from environment variables."""
    env = os.environ if environ is None else environ
    region = env["SCF_REGION"]
    bucket = validate_cos_bucket(env["SCF_COS_BUCKET"])
    bucket_region = (env.get("SCF_COS_REGION") or "").strip() or region
    accelerate = (env.get("SCF_COS_ACCELERATE") or "").strip().lower() in {"1", "true", "yes"}
    namespace = (env.get("SCF_NAMESPACE") or "").strip() or DEFAULT_NAMESPACE
    runtime = (env.get("SCF_RUNTIME") or "").strip() or DEFAULT_RUNTIME
    memory_size = parse_memory_size((env.get("SCF_MEMORY_SIZE") or "").strip())
    timeout = parse_timeout((env.get("SCF_TIMEOUT") or "").strip())
    function = env["SCF_FUNCTION_NAME"]
    step_function = env.get("SCF_STEP_FUNCTION_NAME", "").strip()
    if step_function and step_function == function:
        sys.exit("SCF_STEP_FUNCTION_NAME must differ from SCF_FUNCTION_NAME")
    tmpdir = env.get("TMPDIR") or ".tmp"
    config = Config(
        secret_id=env["TENCENT_SECRET_ID"],
        secret_key=env["TENCENT_SECRET_KEY"],
        region=region,
        function=function,
        archive=env["SCF_ARCHIVE"],
        bucket=bucket,
        bucket_region=bucket_region,
        accelerate=accelerate,
        vpc_id=env["SCF_VPC_ID"],
        subnet_id=env["SCF_SUBNET_ID"],
        environment_file=os.path.join(tmpdir, "runtime.env"),
        namespace=namespace,
        runtime=runtime,
        memory_size=memory_size,
        timeout=timeout,
        deploy_vars=env.get("SCF_DEPLOY_VARS", ""),
    )
    if not step_function:
        return config
    return replace(
        config,
        step_function=step_function,
        step_memory_size=parse_step_memory_size(env.get("SCF_STEP_MEMORY_SIZE", "").strip()),
        step_timeout=parse_timeout(env.get("SCF_STEP_TIMEOUT", "").strip(), "SCF_STEP_TIMEOUT"),
        sweep_cron=env.get("SCF_SWEEP_CRON", "").strip(),
    )


def configure_logging() -> None:
    """Flush stdout immediately and surface qcloud_cos errors."""
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(line_buffering=True)
    logger = logging.getLogger("qcloud_cos")
    logger.setLevel(logging.ERROR)
    logger.propagate = False
    if not any(getattr(handler, "_shinona_cos_handler", False) for handler in logger.handlers):
        handler = logging.StreamHandler(sys.stderr)
        handler.setLevel(logging.ERROR)
        handler._shinona_cos_handler = True
        logger.addHandler(handler)


def credentials(config: Config):
    return credential.Credential(config.secret_id, config.secret_key)


def scf_client_for(config: Config):
    profile = ClientProfile()
    profile.httpProfile.endpoint = "scf.tencentcloudapi.com"
    return scf_client.ScfClient(credentials(config), config.region, profile)


def cos_client(config: Config):
    settings = dict(
        SecretId=config.secret_id,
        SecretKey=config.secret_key,
        Scheme="https",
        Timeout=UPLOAD_TIMEOUT_SECONDS,
        KeepAlive=True,
    )
    if config.accelerate:
        # Use Endpoint (not Domain) so cos-python-sdk-v5 prepends <bucket>.
        settings["Region"] = None
        settings["Endpoint"] = ACCELERATE_ENDPOINT
    else:
        settings["Region"] = config.bucket_region
        settings["AutoSwitchDomainOnRetry"] = True
    return CosS3Client(CosConfig(**settings), retry=UPLOAD_RETRIES_PER_PART)


def format_cos_error(failure: Exception) -> str:
    """Format COS errors with HTTP status, error code, request ID, and raw fallback."""
    if not isinstance(failure, CosServiceError):
        return str(failure)
    status = failure.get_status_code()
    code = failure.get_error_code()
    message = failure.get_error_msg()
    request_id = failure.get_request_id()
    summary = f"HTTP {status} code={code} message={message} request_id={request_id}"
    if str(failure) == "Response Error Msg Is INVALID" or code == "Unknown":
        origin = failure.get_origin_msg()
        if isinstance(origin, bytes):
            origin = origin.decode("utf-8", errors="replace")
        snippet = " ".join(str(origin or "").split())[:300]
        if snippet:
            summary = f"{summary} raw={snippet!r}"
    return summary


def non_retryable_cos_message(config: Config, action: str, failure: CosServiceError) -> str:
    detail = format_cos_error(failure)
    message = f"{action} {config.bucket}: {detail}"
    if failure.get_error_code() == "BucketAccelerateNotEnabled":
        message = (
            f"{message} (enable Global Acceleration on the bucket "
            "or keep SCF_COS_ACCELERATE=false)"
        )
    return message


def runtime_environment(environment_file: str, deploy_vars: str = "") -> dict[str, str]:
    """Read explicit runtime settings from SCF_DEPLOY_VARS or runtime.env."""
    if deploy_vars:
        return parse_runtime_environment(deploy_vars.splitlines(), "SCF_DEPLOY_VARS")
    with open(environment_file, encoding="utf-8") as handle:
        return parse_runtime_environment(handle, "SCF_RUNTIME_ENV")


def parse_runtime_environment(lines, source: str) -> dict[str, str]:
    settings: dict[str, str] = {}
    for line in lines:
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        key = key.strip()
        if not key or not value:
            # Tencent SCF rejects Variable entries with an empty Value.
            continue
        if key.upper().replace("_", "") in DEPLOY_CREDENTIAL_KEYS:
            continue
        settings[key] = value
    for key in REQUIRED_KEYS:
        if not settings.get(key):
            sys.exit(f"{source} must set {key}")
    database = settings["SHINONA_DATABASE"]
    if not database.startswith(DATABASE_SCHEMES):
        sys.exit(f"SHINONA_DATABASE must be a MySQL URL, not {database!r}")
    settings.setdefault("TZ", DEFAULT_TIMEZONE)
    return settings


def archive_digest(archive: str) -> str:
    digest = hashlib.sha256()
    with open(archive, "rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def bucket_region(cos, config: Config) -> None:
    """Verify the bucket is reachable and in SCF_COS_REGION when reported."""
    try:
        location = cos.get_bucket_location(Bucket=config.bucket)
    except CosServiceError as failure:
        if failure.get_error_code() in NON_RETRYABLE_COS_CODES:
            sys.exit(non_retryable_cos_message(config, "cannot access", failure))
        print(f"cannot read the region of {config.bucket}: {format_cos_error(failure)}")
        return
    except CosClientError as failure:
        print(f"cannot read the region of {config.bucket}: {failure}")
        return
    region = str(location.get("LocationConstraint") or location.get("Location") or "").strip()
    if not region:
        print(
            f"bucket {config.bucket} reports no region, "
            f"which means the default region {config.bucket_region}"
        )
        return
    if region != config.bucket_region:
        sys.exit(f"{config.bucket} is in {region} but SCF_COS_REGION says {config.bucket_region}")
    print(f"bucket {config.bucket} answers from {region}")


def _progress_reporter(bucket: str, key: str):
    lock = threading.Lock()
    next_report = 0

    def report(consumed: int, total: int) -> None:
        nonlocal next_report
        with lock:
            if consumed < total and consumed < next_report:
                return
            next_report = consumed + PROGRESS_STEP_BYTES
        percent = (100 * consumed // total) if total else 100
        print(f"uploading {bucket}/{key}: {consumed}/{total} bytes ({percent}%)", flush=True)

    return report


def _object_matches_size(cos, config: Config, key: str, expected: int) -> bool:
    try:
        head = cos.head_object(Bucket=config.bucket, Key=key)
    except CosServiceError as failure:
        if failure.get_status_code() == 404:
            return False
        if failure.get_error_code() in NON_RETRYABLE_COS_CODES:
            sys.exit(non_retryable_cos_message(config, "cannot access", failure))
        print(f"cannot check existing object {config.bucket}/{key}: {format_cos_error(failure)}")
        return False
    except CosClientError as failure:
        print(f"cannot check existing object {config.bucket}/{key}: {failure}")
        return False
    size = int(head["Content-Length"])
    if size == expected:
        print(f"archive already present at {config.bucket}/{key}: {size} bytes")
        return True
    print(
        f"existing object {config.bucket}/{key} holds {size} bytes, "
        f"expected {expected}; re-uploading"
    )
    return False


def upload(cos, config: Config, digest: str, sleep=time.sleep) -> str:
    """Upload the archive to COS unless the digest object already matches."""
    # The key carries the content digest, so a new archive never reuses an
    # object that a previous function version points at. It also stays the same
    # across attempts, which lets a retry continue from the parts that arrived.
    key = f"shinona/{digest}.zip"
    expected = os.path.getsize(config.archive)
    bucket_region(cos, config)
    if _object_matches_size(cos, config, key, expected):
        return key
    for attempt in range(1, UPLOAD_ATTEMPTS + 1):
        try:
            cos.upload_file(
                Bucket=config.bucket,
                Key=key,
                LocalFilePath=config.archive,
                PartSize=UPLOAD_PART_MIB,
                MAXThread=UPLOAD_THREADS,
                progress_callback=_progress_reporter(config.bucket, key),
            )
            break
        except CosServiceError as failure:
            if failure.get_error_code() in NON_RETRYABLE_COS_CODES:
                sys.exit(non_retryable_cos_message(config, "upload failed for", failure))
            detail = format_cos_error(failure)
            print(f"upload attempt {attempt} of {UPLOAD_ATTEMPTS} failed: {detail}")
            if attempt == UPLOAD_ATTEMPTS:
                sys.exit(f"giving up after {UPLOAD_ATTEMPTS} attempts: {detail}")
            sleep(5 * attempt)
        except CosClientError as failure:
            print(f"upload attempt {attempt} of {UPLOAD_ATTEMPTS} failed: {failure}")
            if attempt == UPLOAD_ATTEMPTS:
                sys.exit(f"giving up after {UPLOAD_ATTEMPTS} attempts: {failure}")
            sleep(5 * attempt)
    head = cos.head_object(Bucket=config.bucket, Key=key)
    size = int(head["Content-Length"])
    if size != expected:
        sys.exit(f"{config.bucket}/{key} holds {size} bytes, expected {expected}")
    print(
        f"uploaded {config.archive} to {config.bucket}/{key}: "
        f"{size} bytes in parts of {UPLOAD_PART_MIB} MiB"
    )
    return key


def get_function(scf, config: Config):
    request = models.GetFunctionRequest()
    request.FunctionName = config.function
    request.Namespace = config.namespace
    request.ShowCode = "FALSE"
    return scf.GetFunction(request)


def get_function_if_exists(scf, config: Config):
    """Fetch function details, or return None when the function does not exist."""
    try:
        return get_function(scf, config)
    except TencentCloudSDKException as failure:
        if failure.get_code() in FUNCTION_NOT_FOUND_CODES:
            return None
        raise


def format_status_reason(function) -> str:
    parts = []
    desc = (getattr(function, "StatusDesc", None) or "").strip()
    if desc:
        parts.append(desc)
    for item in getattr(function, "StatusReasons", None) or []:
        code = (getattr(item, "ErrorCode", None) or "").strip()
        msg = (getattr(item, "ErrorMessage", None) or "").strip()
        if code and msg:
            parts.append(f"{code}: {msg}")
        elif code or msg:
            parts.append(code or msg)
    return "; ".join(parts)


def wait_for_idle(scf, config: Config, sleep=time.sleep, initial=None):
    """Ensure the function is not mid-operation before starting a new update."""
    deadline = time.monotonic() + SETTLE_SECONDS
    first = True
    while first or time.monotonic() < deadline:
        function = initial if first and initial is not None else get_function(scf, config)
        status = function.Status
        reason = format_status_reason(function)
        if first:
            print(
                f"current function={config.function} "
                f"namespace={getattr(function, 'Namespace', '') or config.namespace} "
                f"type={getattr(function, 'Type', '') or ''} "
                f"runtime={getattr(function, 'Runtime', '') or ''} "
                f"status={status or ''} "
                f"handler={getattr(function, 'Handler', '') or ''}"
            )
            first = False
        if status == "Active":
            return function
        if status == "UpdateFailed":
            print(
                f"warning: {config.function} is in UpdateFailed ({reason}); "
                "attempting recovery"
            )
            return function
        if status in PENDING_STATUSES:
            print(f"waiting for idle status={status} reason={reason}", flush=True)
            sleep(POLL_SECONDS)
            continue
        if status in FAILED_STATUSES or (status and status.endswith("Failed")):
            sys.exit(f"{config.function} is in {status}: {reason}")
        sys.exit(f"{config.function} has unexpected status {status!r}: {reason}")
    sys.exit(f"{config.function} did not become idle within {SETTLE_SECONDS} seconds")


def settle(scf, config: Config, sleep=time.sleep, grace_seconds=SETTLE_GRACE_SECONDS):
    """Poll GetFunction until the function becomes Active or reaches a Failed status."""
    deadline = time.monotonic() + SETTLE_SECONDS
    while time.monotonic() < deadline:
        function = get_function(scf, config)
        status = function.Status
        reason = format_status_reason(function)
        print(f"status={status} reason={reason}", flush=True)
        if status == "Active":
            if grace_seconds > 0:
                sleep(grace_seconds)
            return function
        if status in FAILED_STATUSES or (status and status.endswith("Failed")):
            sys.exit(f"{config.function} reached {status}: {reason}")
        sleep(POLL_SECONDS)
    sys.exit(f"{config.function} did not become active within {SETTLE_SECONDS} seconds")


def build_code(config: Config, key: str) -> models.Code:
    code = models.Code()
    code.CosBucketName = scf_bucket_name(config.bucket)
    code.CosObjectName = "/" + key
    code.CosBucketRegion = config.bucket_region
    return code


def build_environment(settings: dict[str, str]) -> models.Environment:
    variables = []
    for name, value in settings.items():
        variable = models.Variable()
        variable.Key = name
        variable.Value = value
        variables.append(variable)
    environment = models.Environment()
    environment.Variables = variables
    return environment


def build_vpc_config(config: Config) -> models.VpcConfig:
    vpc = models.VpcConfig()
    vpc.VpcId = config.vpc_id
    vpc.SubnetId = config.subnet_id
    return vpc


def create_function(scf, config: Config, settings: dict[str, str], code: models.Code) -> None:
    """Create a missing SCF function from the COS archive."""
    public_net = models.PublicNetConfigIn()
    public_net.PublicNetStatus = "ENABLE"
    eip = models.EipConfigIn()
    eip.EipStatus = "DISABLE"
    public_net.EipConfig = eip

    request = models.CreateFunctionRequest()
    request.FunctionName = config.function
    request.Namespace = config.namespace
    request.Type = config.function_type
    request.Runtime = config.runtime
    if config.handler:
        request.Handler = config.handler
    request.Code = code
    request.Environment = build_environment(settings)
    request.VpcConfig = build_vpc_config(config)
    request.MemorySize = config.memory_size
    request.Timeout = config.timeout
    request.PublicNetConfig = public_net

    response = scf.CreateFunction(request)
    print(
        f"created {config.function_type} {config.runtime} function {config.function} in namespace "
        f"{config.namespace} from {code.CosBucketName}{code.CosObjectName} "
        f"({code.CosBucketRegion}): {response.RequestId}"
    )


def update_code(scf, config: Config, code: models.Code, current) -> None:
    """Update function code from the uploaded COS object."""
    request = models.UpdateFunctionCodeRequest()
    request.FunctionName = config.function
    request.Namespace = getattr(current, "Namespace", None) or config.namespace
    request.Code = code
    handler = config.handler or getattr(current, "Handler", None)
    if getattr(current, "Type", None) != "HTTP" and handler:
        request.Handler = handler
    response = scf.UpdateFunctionCode(request)
    print(
        f"updated code for {config.function} from {code.CosBucketName}{code.CosObjectName} "
        f"({code.CosBucketRegion}): {response.RequestId}"
    )


def update_configuration(scf, config: Config, settings: dict[str, str], current) -> None:
    """Update function runtime settings and network configuration."""
    request = models.UpdateFunctionConfigurationRequest()
    request.FunctionName = config.function
    request.Namespace = getattr(current, "Namespace", None) or config.namespace
    request.MemorySize = config.memory_size
    request.Timeout = config.timeout
    request.Environment = build_environment(settings)
    request.VpcConfig = build_vpc_config(config)
    if config.function_type == "Event":
        request.PublicNetConfig = models.PublicNetConfigIn()
        request.PublicNetConfig.PublicNetStatus = "ENABLE"
    response = scf.UpdateFunctionConfiguration(request)
    print(
        f"updated configuration for {config.function} in "
        f"{config.vpc_id}/{config.subnet_id} (memory={config.memory_size}MB): {response.RequestId}"
    )


def deploy_function(scf, config: Config, settings: dict[str, str], code: models.Code, *, sleep, grace_seconds) -> str:
    existing = get_function_if_exists(scf, config)
    if existing is None:
        create_function(scf, config, settings, code)
        settle(scf, config, sleep=sleep, grace_seconds=grace_seconds)
        return "created"

    current = wait_for_idle(scf, config, sleep=sleep, initial=existing)
    if config.step_function and current.Type != config.function_type:
        sys.exit(f"{config.function} must be an {config.function_type} function, found {current.Type}")
    if config.function_type == "Event" and current.Runtime != config.runtime:
        sys.exit(f"{config.function} must use {config.runtime}, found {current.Runtime}")
    update_code(scf, config, code, current)
    current = settle(scf, config, sleep=sleep, grace_seconds=grace_seconds)
    update_configuration(scf, config, settings, current)
    settle(scf, config, sleep=sleep, grace_seconds=grace_seconds)
    return "updated"


def find_sweep_trigger(scf, config: Config):
    request = models.ListTriggersRequest()
    request.FunctionName = config.function
    request.Namespace = config.namespace
    offset = 0
    while True:
        response = scf.ListTriggers(request)
        triggers = response.Triggers or []
        for trigger in triggers:
            if trigger.TriggerName == SWEEP_TRIGGER_NAME and trigger.Type == "timer":
                return trigger
        offset += len(triggers)
        if not triggers or offset >= (response.TotalCount or 0):
            return None
        request.Offset = offset


def reconcile_sweep_trigger(scf, config: Config) -> None:
    trigger = find_sweep_trigger(scf, config)
    if trigger is not None:
        if (
            trigger.TriggerDesc == config.sweep_cron
            and trigger.CustomArgument == SWEEP_TRIGGER_ARGUMENT
            and trigger.Qualifier == SWEEP_TRIGGER_QUALIFIER
            and trigger.Enable == 1
        ):
            return
        request = models.DeleteTriggerRequest()
        request.FunctionName = config.function
        request.Namespace = config.namespace
        request.TriggerName = trigger.TriggerName
        request.Type = trigger.Type
        request.Qualifier = trigger.Qualifier
        scf.DeleteTrigger(request)

    request = models.CreateTriggerRequest()
    request.FunctionName = config.function
    request.Namespace = config.namespace
    request.TriggerName = SWEEP_TRIGGER_NAME
    request.Type = "timer"
    request.Qualifier = SWEEP_TRIGGER_QUALIFIER
    request.TriggerDesc = config.sweep_cron
    request.CustomArgument = SWEEP_TRIGGER_ARGUMENT
    request.Enable = "OPEN"
    scf.CreateTrigger(request)


def deploy(
    config: Config,
    cos=None,
    scf=None,
    sleep=time.sleep,
    grace_seconds=SETTLE_GRACE_SECONDS,
) -> dict[str, str]:
    """Upload the archive once and deploy the configured functions."""
    settings = runtime_environment(config.environment_file, config.deploy_vars)
    if not os.path.exists(config.archive):
        sys.exit(f"SCF_ARCHIVE does not exist: {config.archive}")
    cos = cos_client(config) if cos is None else cos
    scf = scf_client_for(config) if scf is None else scf
    key = upload(cos, config, archive_digest(config.archive), sleep=sleep)
    code = build_code(config, key)

    step_action = ""
    if config.step_function:
        settings["SHINONA_SCF_STEP_FUNCTION"] = config.step_function
        settings.setdefault("SHINONA_SCF_NAMESPACE", config.namespace)
        settings.setdefault("SHINONA_SCF_REGION", config.region)
        step_config = replace(
            config,
            function=config.step_function,
            function_type="Event",
            runtime=STEP_RUNTIME,
            handler=STEP_HANDLER,
            memory_size=config.step_memory_size,
            timeout=config.step_timeout,
        )
        step_settings = dict(settings, SHINONA_ROLE="step")
        step_action = deploy_function(
            scf, step_config, step_settings, code, sleep=sleep, grace_seconds=grace_seconds
        )
        if config.sweep_cron:
            reconcile_sweep_trigger(scf, step_config)
        settings["SHINONA_ROLE"] = "api"

    action = deploy_function(scf, config, settings, code, sleep=sleep, grace_seconds=grace_seconds)
    summary = {
        "function": config.function,
        "namespace": config.namespace,
        "action": action,
        "object": f"{config.bucket}/{key}",
        "scf_bucket": scf_bucket_name(config.bucket),
        "region": config.region,
        "vpc": config.vpc_id,
    }
    if config.step_function:
        summary.update(step_function=config.step_function, step_action=step_action)
    print(json.dumps(summary))
    return summary


def main() -> None:
    configure_logging()
    deploy(load_config())


if __name__ == "__main__":
    main()
