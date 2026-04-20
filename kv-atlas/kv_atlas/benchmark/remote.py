"""Remote benchmark execution via Kubernetes Job.

Reads vLLM config from a Deployment or DynamoGraphDeployment, renders a
benchmark Job manifest, submits it, and streams logs back to the terminal.
"""

import json
import re
import subprocess
import sys

import yaml
from rich.console import Console
from rich.panel import Panel
from rich.table import Table

console = Console()


def _job_name(model: str) -> str:
    """Derive a K8s-safe job name from a model ID.

    Takes the last path component, lowercases it, replaces non-alphanumeric
    characters with hyphens, and truncates to fit within 63 chars with the
    ``kv-atlas-benchmark-`` prefix.
    """
    suffix = model.split("/")[-1].lower()
    suffix = re.sub(r"[^a-z0-9-]", "-", suffix)
    suffix = re.sub(r"-{2,}", "-", suffix).strip("-")
    name = f"kv-atlas-benchmark-{suffix}"
    return name[:63].rstrip("-")


def parse_vllm_args(args: list[str]) -> dict[str, str]:
    """Parse vLLM CLI args from a container spec.

    Handles both ``--key=value`` and ``--key value`` (two-element) formats.
    Boolean flags (no value) are stored with value ``"true"``.
    """
    parsed: dict[str, str] = {}
    i = 0
    while i < len(args):
        arg = args[i]
        if not arg.startswith("--"):
            i += 1
            continue

        if "=" in arg:
            key, value = arg.split("=", 1)
            parsed[key] = value
        elif i + 1 < len(args) and not args[i + 1].startswith("--"):
            parsed[arg] = args[i + 1]
            i += 1
        else:
            # Boolean flag
            parsed[arg] = "true"
        i += 1

    return parsed


def parse_deployment_config(deployment_json: dict) -> dict:
    """Extract vLLM configuration from a Deployment's ``kubectl get -o json`` output.

    Returns a dict with keys: model, gpu_type, gpu_count, max_model_len,
    max_num_seqs, max_num_batched_tokens, port.
    """
    metadata = deployment_json.get("metadata", {})
    spec = deployment_json.get("spec", {})
    template_spec = spec.get("template", {}).get("spec", {})
    container = template_spec.get("containers", [{}])[0]
    annotations = metadata.get("annotations", {})

    # Model from command: [vllm, serve, <model>]
    command = container.get("command", [])
    model = None
    for i, elem in enumerate(command):
        if elem == "serve" and i + 1 < len(command):
            model = command[i + 1]
            break

    # GPU type from annotation (strip "nvidia-" prefix to match GPU catalog)
    gpu_type = annotations.get("tokens.datarobot.com/gpu-type")
    if gpu_type and gpu_type.startswith("nvidia-"):
        gpu_type = gpu_type[len("nvidia-"):]

    # GPU count from resource limits or requests
    resources = container.get("resources", {})
    gpu_count = int(
        resources.get("limits", {}).get("nvidia.com/gpu")
        or resources.get("requests", {}).get("nvidia.com/gpu")
        or 1
    )

    # Parse args (both --key=value and --key value formats)
    container_args = container.get("args", [])
    vllm_args = parse_vllm_args(container_args)

    # Also parse command for args after the model (some deployments put args in command)
    if model and command:
        model_idx = command.index(model)
        command_args = command[model_idx + 1 :]
        vllm_args.update(parse_vllm_args(command_args))

    max_model_len = vllm_args.get("--max-model-len")
    max_num_seqs = vllm_args.get("--max-num-seqs")
    max_num_batched_tokens = vllm_args.get("--max-num-batched-tokens")
    kv_cache_dtype = vllm_args.get("--kv-cache-dtype")

    # Port from container ports
    port = 8000
    for p in container.get("ports", []):
        if p.get("name") == "http":
            port = p.get("containerPort", 8000)
            break

    return {
        "model": model,
        "gpu_type": gpu_type,
        "gpu_count": gpu_count,
        "max_model_len": int(max_model_len) if max_model_len else None,
        "max_num_seqs": int(max_num_seqs) if max_num_seqs else None,
        "max_num_batched_tokens": int(max_num_batched_tokens) if max_num_batched_tokens else None,
        "kv_cache_dtype": kv_cache_dtype,
        "port": port,
    }


def parse_dgd_config(dgd_json: dict) -> dict:
    """Extract vLLM configuration from a DynamoGraphDeployment's JSON output.

    Finds the worker service (``componentType: worker``) and extracts container
    config from ``extraPodSpec.mainContainer``.  Also returns
    ``frontend_service_name`` for service URL discovery.

    Returns a dict with keys: model, gpu_type, gpu_count, max_model_len,
    max_num_seqs, max_num_batched_tokens, port, frontend_service_name.
    """
    metadata = dgd_json.get("metadata", {})
    dgd_name = metadata.get("name", "")
    annotations = metadata.get("annotations", {})
    services = dgd_json.get("spec", {}).get("services", {})

    # Find worker and frontend services by componentType
    worker_service = None
    frontend_key = None
    for name, svc in services.items():
        ct = svc.get("componentType", "")
        if ct == "worker":
            worker_service = svc
        elif ct == "frontend":
            frontend_key = name

    if worker_service is None:
        return {
            "model": None, "gpu_type": None, "gpu_count": 1,
            "max_model_len": None, "max_num_seqs": None,
            "max_num_batched_tokens": None, "kv_cache_dtype": None,
            "port": 8000, "frontend_service_name": None,
        }

    container = worker_service.get("extraPodSpec", {}).get("mainContainer", {})

    # GPU type from annotation (strip "nvidia-" prefix to match GPU catalog)
    gpu_type = annotations.get("tokens.datarobot.com/gpu-type")
    if gpu_type and gpu_type.startswith("nvidia-"):
        gpu_type = gpu_type[len("nvidia-"):]

    # Parse command + args together via parse_vllm_args
    command = container.get("command", [])
    container_args = container.get("args", [])
    vllm_args = parse_vllm_args(command + container_args)

    # Model from --model flag (DGD uses dynamo.vllm which takes --model)
    model = vllm_args.get("--model")
    # Fall back to model-name annotation
    if not model:
        model = annotations.get("tokens.datarobot.com/model-name")

    # GPU count: prefer --tensor-parallel-size from args, then resources * nodeCount
    tp_from_args = vllm_args.get("--tensor-parallel-size")
    if tp_from_args:
        gpu_count = int(tp_from_args)
    else:
        gpu_per_node = int(
            worker_service.get("resources", {}).get("limits", {}).get("gpu")
            or container.get("resources", {}).get("limits", {}).get("gpu")
            or 1
        )
        node_count = worker_service.get("multinode", {}).get("nodeCount", 1)
        gpu_count = gpu_per_node * node_count

    max_model_len = vllm_args.get("--max-model-len")
    max_num_seqs = vllm_args.get("--max-num-seqs")
    max_num_batched_tokens = vllm_args.get("--max-num-batched-tokens")
    kv_cache_dtype = vllm_args.get("--kv-cache-dtype")

    # Frontend service name follows Dynamo operator convention
    frontend_service_name = None
    if frontend_key:
        frontend_service_name = f"{dgd_name}-{frontend_key.lower()}"

    return {
        "model": model,
        "gpu_type": gpu_type,
        "gpu_count": gpu_count,
        "max_model_len": int(max_model_len) if max_model_len else None,
        "max_num_seqs": int(max_num_seqs) if max_num_seqs else None,
        "max_num_batched_tokens": int(max_num_batched_tokens) if max_num_batched_tokens else None,
        "kv_cache_dtype": kv_cache_dtype,
        "port": 8000,
        "frontend_service_name": frontend_service_name,
    }


def patch_resource_annotations(
    resource_name: str,
    namespace: str,
    annotations: dict[str, str | None],
    resource_kind: str = "Deployment",
) -> None:
    """Patch annotations on a Deployment or DynamoGraphDeployment.

    Uses in-cluster config when running inside a pod, falls back to
    local kubeconfig for development.  Requires the ``kubernetes`` package
    (install via ``pip install kv-atlas[remote]``).
    """
    try:
        from kubernetes import client, config as k8s_config
    except ImportError:
        raise RuntimeError(
            "kubernetes package required for annotation patching: "
            "pip install kv-atlas[remote]"
        )

    try:
        k8s_config.load_incluster_config()
    except k8s_config.ConfigException:
        k8s_config.load_kube_config()

    body = {"metadata": {"annotations": annotations}}

    if resource_kind == "DynamoGraphDeployment":
        custom_api = client.CustomObjectsApi()
        custom_api.patch_namespaced_custom_object(
            group="nvidia.com",
            version="v1alpha1",
            namespace=namespace,
            plural="dynamographdeployments",
            name=resource_name,
            body=body,
        )
    else:
        apps_v1 = client.AppsV1Api()
        apps_v1.patch_namespaced_deployment(
            name=resource_name,
            namespace=namespace,
            body=body,
        )

    kind_label = "dynamographdeployment" if resource_kind == "DynamoGraphDeployment" else "deployment"
    console.print(
        f"[green]Patched {len(annotations)} annotation(s) on "
        f"{kind_label}/{resource_name} in {namespace}[/]"
    )


def patch_deployment_annotations(
    deployment_name: str,
    namespace: str,
    annotations: dict[str, str | None],
) -> None:
    """Backward-compatible wrapper for :func:`patch_resource_annotations`."""
    patch_resource_annotations(deployment_name, namespace, annotations, resource_kind="Deployment")


def discover_service_url(deployment_name: str, namespace: str) -> str:
    """Discover the in-cluster Service URL for a Deployment.

    Runs ``kubectl get service`` and constructs the cluster-local URL.
    Falls back to ``<deployment_name>:8000`` if no Service is found.
    """
    try:
        result = subprocess.run(
            ["kubectl", "get", "service", deployment_name, "-n", namespace, "-o", "json"],
            capture_output=True,
            text=True,
            check=True,
        )
        svc = json.loads(result.stdout)
        ports = svc.get("spec", {}).get("ports", [])
        port = 8000
        for p in ports:
            if p.get("name") == "http":
                port = p.get("port", 8000)
                break
        return f"http://{deployment_name}.{namespace}.svc.cluster.local:{port}"
    except subprocess.CalledProcessError:
        console.print(
            f"[yellow]Warning: Service {deployment_name} not found, "
            f"falling back to {deployment_name}:8000[/]"
        )
        return f"http://{deployment_name}.{namespace}.svc.cluster.local:8000"


def discover_dgd_service_url(
    dgd_name: str, frontend_service_name: str | None, namespace: str
) -> str:
    """Discover the in-cluster Service URL for a DynamoGraphDeployment.

    The Dynamo operator creates services named ``<dgd>-<service-key-lower>``.
    Tries the frontend service first, falls back to ``<dgd_name>-frontend:8000``.
    """
    candidates = [
        frontend_service_name,
        f"{dgd_name}-frontend",
    ]
    for svc_name in candidates:
        if not svc_name:
            continue
        try:
            result = subprocess.run(
                ["kubectl", "get", "service", svc_name, "-n", namespace, "-o", "json"],
                capture_output=True,
                text=True,
                check=True,
            )
            svc = json.loads(result.stdout)
            ports = svc.get("spec", {}).get("ports", [])
            port = 8000
            for p in ports:
                if p.get("name") == "http":
                    port = p.get("port", 8000)
                    break
            return f"http://{svc_name}.{namespace}.svc.cluster.local:{port}"
        except subprocess.CalledProcessError:
            continue

    fallback = frontend_service_name or f"{dgd_name}-frontend"
    console.print(
        f"[yellow]Warning: Could not find frontend service, "
        f"falling back to {fallback}:8000[/]"
    )
    return f"http://{fallback}.{namespace}.svc.cluster.local:8000"


def render_job_manifest(
    config: dict,
    namespace: str,
    kv_atlas_image: str,
    max_latency: int,
    num_prompts: int,
    backend_url: str,
    deployment_name: str | None = None,
    resource_kind: str = "Deployment",
) -> str:
    """Build a benchmark Job manifest as YAML.

    Constructs the manifest as a Python dict and serializes via ``yaml.dump``.
    When *deployment_name* is provided the Job container receives
    ``--deployment-name`` / ``--deployment-namespace`` args and the pod spec
    includes a ``serviceAccountName`` so it can patch annotations.
    """
    job_name = _job_name(config["model"])

    benchmark_args = [
        config["model"],
        f"--url={backend_url}",
        f"--max-latency={max_latency}",
        f"--num-prompts={num_prompts}",
        "--output=/results",
    ]
    if config.get("gpu_type"):
        benchmark_args.append(f"--gpu={config['gpu_type']}")
    if config.get("gpu_count") and config["gpu_count"] > 1:
        benchmark_args.append(f"--tp={config['gpu_count']}")
    if config.get("max_model_len"):
        benchmark_args.append(f"--max-len={config['max_model_len']}")
    if config.get("max_num_seqs"):
        benchmark_args.append(f"--max-num-seqs={config['max_num_seqs']}")
    if config.get("max_num_batched_tokens"):
        benchmark_args.append(f"--max-num-batched-tokens={config['max_num_batched_tokens']}")
    if config.get("kv_cache_dtype"):
        benchmark_args.append(f"--kv-cache-dtype={config['kv_cache_dtype']}")
    if deployment_name:
        benchmark_args.append(f"--deployment-name={deployment_name}")
        benchmark_args.append(f"--deployment-namespace={namespace}")
        if resource_kind != "Deployment":
            benchmark_args.append(f"--resource-kind={resource_kind}")

    pod_spec: dict = {
        "restartPolicy": "Never",
        "imagePullSecrets": [{"name": "dockerhub-image-pull-secret"}],
        "containers": [
            {
                "name": "kv-atlas",
                "image": kv_atlas_image,
                "imagePullPolicy": "Always",
                "command": ["kv-atlas", "benchmark"],
                "args": benchmark_args,
                "env": [{"name": "PYTHONUNBUFFERED", "value": "1"}],
                "resources": {
                    "requests": {"cpu": "1", "memory": "2Gi"},
                    "limits": {"cpu": "2", "memory": "4Gi"},
                },
                "volumeMounts": [
                    {"name": "results", "mountPath": "/results"},
                ],
            }
        ],
        "volumes": [{"name": "results", "emptyDir": {}}],
    }

    if deployment_name:
        pod_spec["serviceAccountName"] = f"{job_name}-sa"

    job = {
        "apiVersion": "batch/v1",
        "kind": "Job",
        "metadata": {
            "name": job_name,
            "namespace": namespace,
            "labels": {
                "app.kubernetes.io/component": "kv-atlas-benchmark",
                "app.kubernetes.io/part-of": "token-factory",
            },
        },
        "spec": {
            "backoffLimit": 2,
            "ttlSecondsAfterFinished": 3600,
            "template": {
                "metadata": {
                    "labels": {
                        "app.kubernetes.io/component": "kv-atlas-benchmark",
                        "app.kubernetes.io/part-of": "token-factory",
                    },
                },
                "spec": pod_spec,
            },
        },
    }

    return yaml.dump(job, default_flow_style=False, sort_keys=False)


def render_rbac_manifests(
    job_name: str,
    namespace: str,
    deployment_name: str,
    resource_kind: str = "Deployment",
) -> str:
    """Render ServiceAccount, Role, and RoleBinding for annotation patching.

    The Role grants ``get`` and ``patch`` on the specific resource only
    (scoped via ``resourceNames``).
    """
    sa_name = f"{job_name}-sa"
    role_name = f"{job_name}-role"
    binding_name = f"{job_name}-rolebinding"

    if resource_kind == "DynamoGraphDeployment":
        rule = {
            "apiGroups": ["nvidia.com"],
            "resources": ["dynamographdeployments"],
            "resourceNames": [deployment_name],
            "verbs": ["get", "patch"],
        }
    else:
        rule = {
            "apiGroups": ["apps"],
            "resources": ["deployments"],
            "resourceNames": [deployment_name],
            "verbs": ["get", "patch"],
        }

    manifests = [
        {
            "apiVersion": "v1",
            "kind": "ServiceAccount",
            "metadata": {"name": sa_name, "namespace": namespace},
        },
        {
            "apiVersion": "rbac.authorization.k8s.io/v1",
            "kind": "Role",
            "metadata": {"name": role_name, "namespace": namespace},
            "rules": [rule],
        },
        {
            "apiVersion": "rbac.authorization.k8s.io/v1",
            "kind": "RoleBinding",
            "metadata": {"name": binding_name, "namespace": namespace},
            "roleRef": {
                "apiGroup": "rbac.authorization.k8s.io",
                "kind": "Role",
                "name": role_name,
            },
            "subjects": [
                {
                    "kind": "ServiceAccount",
                    "name": sa_name,
                    "namespace": namespace,
                },
            ],
        },
    ]

    return yaml.dump_all(manifests, default_flow_style=False, sort_keys=False)


def submit_job(manifest: str, namespace: str) -> str:
    """Submit a Job manifest via ``kubectl apply -f -``.

    Returns the Job name.
    """
    result = subprocess.run(
        ["kubectl", "apply", "-n", namespace, "-f", "-"],
        input=manifest,
        capture_output=True,
        text=True,
        check=True,
    )
    console.print(f"[dim]{result.stdout.strip()}[/]")

    # Extract job name from the manifest
    job = yaml.safe_load(manifest)
    return job["metadata"]["name"]


def stream_logs(job_name: str, namespace: str) -> None:
    """Wait for the Job's pod to start, then stream logs to stdout."""
    console.print(f"[dim]Waiting for job/{job_name} pod to start...[/]")

    # Wait for pod to be created and running
    try:
        subprocess.run(
            [
                "kubectl", "wait", f"--for=condition=ready", "pod",
                "-l", f"job-name={job_name}",
                "-n", namespace,
                "--timeout=600s",
            ],
            capture_output=True,
            text=True,
            check=True,
        )
    except subprocess.CalledProcessError:
        # Pod may have already completed or failed — try streaming logs anyway
        console.print("[yellow]Pod did not reach Ready state, attempting to stream logs...[/]")

    console.print(f"[bold]Streaming logs from job/{job_name}:[/]\n")

    # Stream logs to stdout
    proc = subprocess.run(
        ["kubectl", "logs", "-f", f"job/{job_name}", "-n", namespace],
        stdout=sys.stdout,
        stderr=sys.stderr,
    )

    if proc.returncode != 0:
        console.print(f"[red]Log streaming exited with code {proc.returncode}[/]")


def run_remote_benchmark(
    deployment: str,
    namespace: str,
    max_latency: int,
    num_prompts: int,
    kv_atlas_image: str,
    resource_kind: str | None = None,
) -> None:
    """Orchestrate a remote benchmark: read resource, render Job, submit, stream logs.

    Supports both Deployment and DynamoGraphDeployment backends.  When
    *resource_kind* is ``None``, auto-detects by trying Deployment first,
    then DynamoGraphDeployment.
    """
    # 1. Fetch resource spec (auto-detect kind if not specified)
    resource_json = None

    if resource_kind in (None, "Deployment"):
        console.print(f"[bold]Looking for Deployment {deployment} in namespace {namespace}...[/]")
        try:
            result = subprocess.run(
                ["kubectl", "get", "deployment", deployment, "-n", namespace, "-o", "json"],
                capture_output=True, text=True, check=True,
            )
            resource_json = json.loads(result.stdout)
            resource_kind = "Deployment"
        except subprocess.CalledProcessError:
            if resource_kind == "Deployment":
                console.print(f"[red]Failed to get Deployment {deployment}[/]")
                raise SystemExit(1)

    if resource_json is None and resource_kind in (None, "DynamoGraphDeployment"):
        console.print(f"[bold]Looking for DynamoGraphDeployment {deployment} in namespace {namespace}...[/]")
        try:
            result = subprocess.run(
                ["kubectl", "get", "dynamographdeployment.nvidia.com", deployment,
                 "-n", namespace, "-o", "json"],
                capture_output=True, text=True, check=True,
            )
            resource_json = json.loads(result.stdout)
            resource_kind = "DynamoGraphDeployment"
        except subprocess.CalledProcessError:
            if resource_kind == "DynamoGraphDeployment":
                console.print(f"[red]Failed to get DynamoGraphDeployment {deployment}[/]")
                raise SystemExit(1)

    if resource_json is None:
        console.print(
            f"[red]Could not find Deployment or DynamoGraphDeployment "
            f"named {deployment} in namespace {namespace}[/]"
        )
        raise SystemExit(1)

    console.print(f"[bold]Found {resource_kind}: {deployment}[/]")

    # 2. Parse config
    if resource_kind == "DynamoGraphDeployment":
        config = parse_dgd_config(resource_json)
    else:
        config = parse_deployment_config(resource_json)

    if not config["model"]:
        console.print(f"[red]Could not extract model from {resource_kind} spec.[/]")
        raise SystemExit(1)
    if not config["gpu_type"]:
        console.print(
            f"[red]Could not determine GPU type. "
            f"Set the tokens.datarobot.com/gpu-type annotation on the {resource_kind}.[/]"
        )
        raise SystemExit(1)

    # 3. Discover service URL
    if resource_kind == "DynamoGraphDeployment":
        backend_url = discover_dgd_service_url(
            deployment, config.get("frontend_service_name"), namespace
        )
    else:
        backend_url = discover_service_url(deployment, namespace)

    # 4. Print config summary
    config_table = Table(show_header=False, box=None)
    config_table.add_column("Key", style="dim")
    config_table.add_column("Value")
    config_table.add_row("Resource", f"{resource_kind}/{deployment}")
    config_table.add_row("Model", config["model"])
    config_table.add_row("GPU Type", config.get("gpu_type") or "unknown")
    config_table.add_row("GPU Count", str(config["gpu_count"]))
    config_table.add_row("Backend URL", backend_url)
    if config.get("max_model_len"):
        config_table.add_row("Max Model Len", str(config["max_model_len"]))
    if config.get("max_num_seqs"):
        config_table.add_row("Max Num Seqs", str(config["max_num_seqs"]))
    if config.get("max_num_batched_tokens"):
        config_table.add_row("Max Batched Tokens", str(config["max_num_batched_tokens"]))
    if config.get("kv_cache_dtype"):
        config_table.add_row("KV Cache Dtype", config["kv_cache_dtype"])
    config_table.add_row("Latency Target", f"{max_latency}ms")
    config_table.add_row("Num Prompts", str(num_prompts))
    config_table.add_row("KV Atlas Image", kv_atlas_image)
    console.print(Panel(config_table, title="[bold]Remote Benchmark Configuration[/]"))

    # 5. Derive job name and set up RBAC for annotation patching
    job_name = _job_name(config["model"])
    rbac_manifest = render_rbac_manifests(job_name, namespace, deployment, resource_kind=resource_kind)

    console.print("[bold]Creating RBAC resources...[/]")
    try:
        subprocess.run(
            ["kubectl", "apply", "-n", namespace, "-f", "-"],
            input=rbac_manifest,
            capture_output=True, text=True, check=True,
        )
    except subprocess.CalledProcessError as e:
        console.print(f"[red]Failed to create RBAC: {e.stderr.strip()}[/]")
        raise SystemExit(1)

    # 6. Render and submit Job (with deployment_name for auto-patching)
    manifest = render_job_manifest(
        config=config,
        namespace=namespace,
        kv_atlas_image=kv_atlas_image,
        max_latency=max_latency,
        num_prompts=num_prompts,
        backend_url=backend_url,
        deployment_name=deployment,
        resource_kind=resource_kind,
    )

    console.print("[bold]Submitting benchmark job...[/]")
    job_name = submit_job(manifest, namespace)

    # 7. Stream logs (if streaming fails, wait for Job to finish)
    try:
        stream_logs(job_name, namespace)
    except Exception:
        console.print("[yellow]Log streaming failed, waiting for Job to complete...[/]")

    # 8. Wait for Job completion before cleaning up RBAC
    try:
        subprocess.run(
            ["kubectl", "wait", f"--for=condition=complete", f"job/{job_name}",
             "-n", namespace, "--timeout=1800s"],
            capture_output=True, text=True, check=True,
        )
        console.print(f"[green]Job {job_name} completed[/]")
    except subprocess.CalledProcessError:
        # Check if it failed rather than timed out
        try:
            subprocess.run(
                ["kubectl", "wait", f"--for=condition=failed", f"job/{job_name}",
                 "-n", namespace, "--timeout=5s"],
                capture_output=True, text=True, check=True,
            )
            console.print(f"[red]Job {job_name} failed[/]")
        except subprocess.CalledProcessError:
            console.print(f"[yellow]Job {job_name} may still be running[/]")

    # 9. Cleanup RBAC resources
    sa_name = f"{job_name}-sa"
    role_name = f"{job_name}-role"
    binding_name = f"{job_name}-rolebinding"
    console.print("[dim]Cleaning up RBAC resources...[/]")
    for kind, name in [
        ("rolebinding", binding_name),
        ("role", role_name),
        ("serviceaccount", sa_name),
    ]:
        try:
            subprocess.run(
                ["kubectl", "delete", kind, name, "-n", namespace, "--ignore-not-found"],
                capture_output=True,
                text=True,
            )
        except subprocess.CalledProcessError:
            pass
