"""Tests for kv_atlas.benchmark.remote module."""

import yaml
import pytest

from kv_atlas.benchmark.remote import (
    _job_name,
    parse_deployment_config,
    parse_dgd_config,
    parse_vllm_args,
    render_job_manifest,
    render_rbac_manifests,
)


# ---------------------------------------------------------------------------
# parse_vllm_args
# ---------------------------------------------------------------------------


class TestParseVllmArgs:
    def test_key_equals_value(self):
        args = ["--max-model-len=1024", "--max-num-seqs=58", "--gpu-memory-utilization=0.95"]
        result = parse_vllm_args(args)
        assert result == {
            "--max-model-len": "1024",
            "--max-num-seqs": "58",
            "--gpu-memory-utilization": "0.95",
        }

    def test_key_value_two_elements(self):
        args = ["--max-model-len", "256", "--max-num-seqs", "16", "--port", "8000"]
        result = parse_vllm_args(args)
        assert result == {
            "--max-model-len": "256",
            "--max-num-seqs": "16",
            "--port": "8000",
        }

    def test_boolean_flag(self):
        args = ["--enable-chunked-prefill", "--disable-log-requests"]
        result = parse_vllm_args(args)
        assert result == {
            "--enable-chunked-prefill": "true",
            "--disable-log-requests": "true",
        }

    def test_mixed_formats(self):
        args = [
            "--host=0.0.0.0",
            "--port", "8000",
            "--enable-chunked-prefill",
            "--max-model-len=1024",
        ]
        result = parse_vllm_args(args)
        assert result["--host"] == "0.0.0.0"
        assert result["--port"] == "8000"
        assert result["--enable-chunked-prefill"] == "true"
        assert result["--max-model-len"] == "1024"

    def test_empty_args(self):
        assert parse_vllm_args([]) == {}

    def test_non_flag_args_skipped(self):
        args = ["vllm", "serve", "Qwen/Qwen3-8B", "--port=8000"]
        result = parse_vllm_args(args)
        assert result == {"--port": "8000"}


# ---------------------------------------------------------------------------
# parse_deployment_config — fixtures from real deployments
# ---------------------------------------------------------------------------


@pytest.fixture
def dev_deployment() -> dict:
    """Deployment JSON matching hack/dev/manifests/vllm-deployment-backend.yaml.

    Uses --key=value arg format.
    """
    return {
        "metadata": {
            "name": "tokenpool-backend-69a6ed4ae922b8bdde08a999",
            "namespace": "token-factory",
            "annotations": {
                "tokens.datarobot.com/gpu-type": "nvidia-a10g",
                "tokens.datarobot.com/tokens-per-second": "216",
                "tokens.datarobot.com/kv-cache-gib": "8",
            },
        },
        "spec": {
            "template": {
                "spec": {
                    "containers": [
                        {
                            "name": "tokenpool-backend-69a6ed4ae922b8bdde08a999",
                            "command": ["vllm", "serve", "Qwen/Qwen3-8B"],
                            "args": [
                                "--host=0.0.0.0",
                                "--port=8000",
                                "--max-model-len=1024",
                                "--max-num-seqs=58",
                                "--max-num-batched-tokens=4096",
                                "--gpu-memory-utilization=0.95",
                                "--enable-chunked-prefill",
                                "--disable-log-requests",
                            ],
                            "ports": [
                                {"containerPort": 8000, "name": "http"},
                            ],
                            "resources": {
                                "requests": {"cpu": "4", "memory": "24Gi", "nvidia.com/gpu": "1"},
                                "limits": {"cpu": "4", "memory": "24Gi", "nvidia.com/gpu": "1"},
                            },
                        }
                    ]
                }
            }
        },
    }


@pytest.fixture
def test_deployment() -> dict:
    """Deployment JSON matching tests/fixtures/backend-deployment-vllm.yaml.

    Uses --key value (two-element) arg format.
    """
    return {
        "metadata": {
            "name": "qwen3-8b-backend",
            "namespace": "tokenpool-testing",
            "annotations": {
                "tokens.datarobot.com/gpu-type": "nvidia-gb10",
                "tokens.datarobot.com/tokens-per-second": "216",
            },
        },
        "spec": {
            "template": {
                "spec": {
                    "containers": [
                        {
                            "name": "vllm",
                            "command": ["vllm", "serve", "nvidia/Qwen3-8B-NVFP4"],
                            "args": [
                                "--host",
                                "0.0.0.0",
                                "--port",
                                "8000",
                                "--max-model-len",
                                "256",
                                "--max-num-seqs",
                                "16",
                                "--max-num-batched-tokens",
                                "4096",
                                "--gpu-memory-utilization",
                                "0.70",
                                "--disable-log-requests",
                            ],
                            "ports": [
                                {"containerPort": 8000, "name": "http"},
                            ],
                            "resources": {
                                "limits": {
                                    "memory": "16Gi",
                                    "cpu": "4",
                                    "nvidia.com/gpu": "1",
                                },
                            },
                        }
                    ]
                }
            }
        },
    }


class TestParseDeploymentConfig:
    def test_dev_deployment_equals_format(self, dev_deployment):
        config = parse_deployment_config(dev_deployment)
        assert config["model"] == "Qwen/Qwen3-8B"
        assert config["gpu_type"] == "a10g"
        assert config["gpu_count"] == 1
        assert config["max_model_len"] == 1024
        assert config["max_num_seqs"] == 58
        assert config["max_num_batched_tokens"] == 4096
        assert config["port"] == 8000

    def test_test_deployment_two_element_format(self, test_deployment):
        config = parse_deployment_config(test_deployment)
        assert config["model"] == "nvidia/Qwen3-8B-NVFP4"
        assert config["gpu_type"] == "gb10"
        assert config["gpu_count"] == 1
        assert config["max_model_len"] == 256
        assert config["max_num_seqs"] == 16
        assert config["max_num_batched_tokens"] == 4096
        assert config["port"] == 8000

    def test_missing_annotations(self):
        deployment = {
            "metadata": {"name": "test", "annotations": {}},
            "spec": {
                "template": {
                    "spec": {
                        "containers": [
                            {
                                "command": ["vllm", "serve", "my-model"],
                                "args": [],
                                "ports": [{"containerPort": 9000, "name": "http"}],
                                "resources": {},
                            }
                        ]
                    }
                }
            },
        }
        config = parse_deployment_config(deployment)
        assert config["model"] == "my-model"
        assert config["gpu_type"] is None
        assert config["gpu_count"] == 1
        assert config["max_model_len"] is None
        assert config["port"] == 9000

    def test_kv_cache_dtype_extracted(self, test_deployment):
        """Test that --kv-cache-dtype is extracted from Deployment args."""
        container = test_deployment["spec"]["template"]["spec"]["containers"][0]
        container["args"].extend(["--kv-cache-dtype", "fp8"])
        config = parse_deployment_config(test_deployment)
        assert config["kv_cache_dtype"] == "fp8"

    def test_kv_cache_dtype_none_when_absent(self, dev_deployment):
        """Test that kv_cache_dtype is None when not specified."""
        config = parse_deployment_config(dev_deployment)
        assert config["kv_cache_dtype"] is None

    def test_gpu_count_from_limits(self):
        deployment = {
            "metadata": {"name": "test", "annotations": {}},
            "spec": {
                "template": {
                    "spec": {
                        "containers": [
                            {
                                "command": ["vllm", "serve", "my-model"],
                                "args": [],
                                "ports": [],
                                "resources": {
                                    "limits": {"nvidia.com/gpu": "4"},
                                },
                            }
                        ]
                    }
                }
            },
        }
        config = parse_deployment_config(deployment)
        assert config["gpu_count"] == 4


# ---------------------------------------------------------------------------
# render_job_manifest
# ---------------------------------------------------------------------------


class TestRenderJobManifest:
    def test_valid_yaml_structure(self):
        config = {
            "model": "Qwen/Qwen3-8B",
            "gpu_type": "a10g",
            "gpu_count": 1,
            "max_model_len": 1024,
            "max_num_seqs": 58,
            "max_num_batched_tokens": 4096,
            "port": 8000,
        }
        manifest = render_job_manifest(
            config=config,
            namespace="token-factory",
            kv_atlas_image="localhost:5000/kv-atlas:v0.2.0",
            max_latency=500,
            num_prompts=200,
            backend_url="http://my-backend.token-factory.svc.cluster.local:8000",
        )

        job = yaml.safe_load(manifest)

        assert job["apiVersion"] == "batch/v1"
        assert job["kind"] == "Job"
        assert job["metadata"]["namespace"] == "token-factory"
        assert "kv-atlas-benchmark" in job["metadata"]["name"]
        assert job["spec"]["backoffLimit"] == 2

        container = job["spec"]["template"]["spec"]["containers"][0]
        assert container["image"] == "localhost:5000/kv-atlas:v0.2.0"
        assert container["command"] == ["kv-atlas", "benchmark"]
        assert "Qwen/Qwen3-8B" in container["args"]
        assert "--url=http://my-backend.token-factory.svc.cluster.local:8000" in container["args"]
        assert "--gpu=a10g" in container["args"]
        assert "--max-len=1024" in container["args"]
        assert "--max-num-seqs=58" in container["args"]
        assert "--max-num-batched-tokens=4096" in container["args"]
        assert "--max-latency=500" in container["args"]
        assert "--num-prompts=200" in container["args"]

    def test_optional_fields_omitted(self):
        config = {
            "model": "Qwen/Qwen3-8B",
            "gpu_type": None,
            "gpu_count": 1,
            "max_model_len": None,
            "max_num_seqs": None,
            "max_num_batched_tokens": None,
            "port": 8000,
        }
        manifest = render_job_manifest(
            config=config,
            namespace="default",
            kv_atlas_image="localhost:5000/kv-atlas:latest",
            max_latency=1000,
            num_prompts=50,
            backend_url="http://backend:8000",
        )

        job = yaml.safe_load(manifest)
        container = job["spec"]["template"]["spec"]["containers"][0]
        args = container["args"]

        # These should NOT appear when values are None
        assert not any(a.startswith("--gpu=") for a in args)
        assert not any(a.startswith("--max-len=") for a in args)
        assert not any(a.startswith("--max-num-seqs=") for a in args)
        assert not any(a.startswith("--max-num-batched-tokens=") for a in args)

        # These should still appear
        assert "--max-latency=1000" in args
        assert "--num-prompts=50" in args

    def test_job_name_truncated(self):
        config = {
            "model": "organization/very-long-model-name-that-exceeds-kubernetes-limits",
            "gpu_type": "h100",
            "gpu_count": 1,
            "max_model_len": None,
            "max_num_seqs": None,
            "max_num_batched_tokens": None,
            "port": 8000,
        }
        manifest = render_job_manifest(
            config=config,
            namespace="default",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=100,
            backend_url="http://backend:8000",
        )

        job = yaml.safe_load(manifest)
        assert len(job["metadata"]["name"]) <= 63

    def test_tp_included_for_multi_gpu(self):
        config = {
            "model": "Qwen/Qwen3-8B",
            "gpu_type": "a10g",
            "gpu_count": 4,
            "max_model_len": 1024,
            "max_num_seqs": None,
            "max_num_batched_tokens": None,
            "port": 8000,
        }
        manifest = render_job_manifest(
            config=config,
            namespace="default",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=100,
            backend_url="http://backend:8000",
        )
        job = yaml.safe_load(manifest)
        args = job["spec"]["template"]["spec"]["containers"][0]["args"]
        assert "--tp=4" in args

    def test_tp_omitted_for_single_gpu(self):
        config = {
            "model": "Qwen/Qwen3-8B",
            "gpu_type": "a10g",
            "gpu_count": 1,
            "max_model_len": 1024,
            "max_num_seqs": None,
            "max_num_batched_tokens": None,
            "port": 8000,
        }
        manifest = render_job_manifest(
            config=config,
            namespace="default",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=100,
            backend_url="http://backend:8000",
        )
        job = yaml.safe_load(manifest)
        args = job["spec"]["template"]["spec"]["containers"][0]["args"]
        assert not any(a.startswith("--tp=") for a in args)

    def test_labels_present(self):
        config = {
            "model": "Qwen/Qwen3-8B",
            "gpu_type": "h100",
            "gpu_count": 1,
            "max_model_len": None,
            "max_num_seqs": None,
            "max_num_batched_tokens": None,
            "port": 8000,
        }
        manifest = render_job_manifest(
            config=config,
            namespace="default",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=100,
            backend_url="http://backend:8000",
        )

        job = yaml.safe_load(manifest)
        labels = job["metadata"]["labels"]
        assert labels["app.kubernetes.io/component"] == "kv-atlas-benchmark"
        assert labels["app.kubernetes.io/part-of"] == "token-factory"

        pod_labels = job["spec"]["template"]["metadata"]["labels"]
        assert pod_labels["app.kubernetes.io/component"] == "kv-atlas-benchmark"


# ---------------------------------------------------------------------------
# _job_name helper
# ---------------------------------------------------------------------------


class TestJobName:
    def test_simple_model(self):
        assert _job_name("Qwen/Qwen3-8B") == "kv-atlas-benchmark-qwen3-8b"

    def test_truncation(self):
        name = _job_name("organization/very-long-model-name-that-exceeds-kubernetes-limits-completely")
        assert len(name) <= 63
        assert not name.endswith("-")

    def test_sanitization(self):
        name = _job_name("org/Model_Name.v2+special")
        assert name == "kv-atlas-benchmark-model-name-v2-special"

    def test_consecutive_hyphens_collapsed(self):
        name = _job_name("org/model--name")
        assert "--" not in name


# ---------------------------------------------------------------------------
# render_job_manifest — deployment_name integration
# ---------------------------------------------------------------------------


class TestRenderJobManifestDeployment:
    @pytest.fixture
    def base_config(self):
        return {
            "model": "Qwen/Qwen3-8B",
            "gpu_type": "a10g",
            "gpu_count": 1,
            "max_model_len": 1024,
            "max_num_seqs": 58,
            "max_num_batched_tokens": 4096,
            "port": 8000,
        }

    def test_deployment_name_args_in_manifest(self, base_config):
        manifest = render_job_manifest(
            config=base_config,
            namespace="token-factory",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=200,
            backend_url="http://backend:8000",
            deployment_name="my-deployment",
        )
        job = yaml.safe_load(manifest)
        args = job["spec"]["template"]["spec"]["containers"][0]["args"]
        assert "--deployment-name=my-deployment" in args
        assert "--deployment-namespace=token-factory" in args

    def test_service_account_set_when_deployment_name(self, base_config):
        manifest = render_job_manifest(
            config=base_config,
            namespace="token-factory",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=200,
            backend_url="http://backend:8000",
            deployment_name="my-deployment",
        )
        job = yaml.safe_load(manifest)
        pod_spec = job["spec"]["template"]["spec"]
        assert "serviceAccountName" in pod_spec
        assert pod_spec["serviceAccountName"].endswith("-sa")

    def test_no_service_account_without_deployment_name(self, base_config):
        manifest = render_job_manifest(
            config=base_config,
            namespace="token-factory",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=200,
            backend_url="http://backend:8000",
        )
        job = yaml.safe_load(manifest)
        pod_spec = job["spec"]["template"]["spec"]
        assert "serviceAccountName" not in pod_spec

    def test_no_deployment_args_without_deployment_name(self, base_config):
        manifest = render_job_manifest(
            config=base_config,
            namespace="token-factory",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=200,
            backend_url="http://backend:8000",
        )
        job = yaml.safe_load(manifest)
        args = job["spec"]["template"]["spec"]["containers"][0]["args"]
        assert not any(a.startswith("--deployment-name=") for a in args)
        assert not any(a.startswith("--deployment-namespace=") for a in args)


# ---------------------------------------------------------------------------
# render_rbac_manifests
# ---------------------------------------------------------------------------


class TestRenderRbacManifests:
    def test_produces_three_manifests(self):
        output = render_rbac_manifests(
            job_name="kv-atlas-benchmark-qwen3-8b",
            namespace="token-factory",
            deployment_name="my-deployment",
        )
        docs = list(yaml.safe_load_all(output))
        assert len(docs) == 3

    def test_service_account(self):
        docs = list(yaml.safe_load_all(render_rbac_manifests(
            "kv-atlas-benchmark-qwen3-8b", "token-factory", "my-deployment",
        )))
        sa = docs[0]
        assert sa["kind"] == "ServiceAccount"
        assert sa["metadata"]["name"] == "kv-atlas-benchmark-qwen3-8b-sa"
        assert sa["metadata"]["namespace"] == "token-factory"

    def test_role_resource_names(self):
        docs = list(yaml.safe_load_all(render_rbac_manifests(
            "kv-atlas-benchmark-qwen3-8b", "token-factory", "my-deployment",
        )))
        role = docs[1]
        assert role["kind"] == "Role"
        rule = role["rules"][0]
        assert rule["resourceNames"] == ["my-deployment"]
        assert "get" in rule["verbs"]
        assert "patch" in rule["verbs"]
        assert rule["resources"] == ["deployments"]
        assert rule["apiGroups"] == ["apps"]

    def test_role_binding(self):
        docs = list(yaml.safe_load_all(render_rbac_manifests(
            "kv-atlas-benchmark-qwen3-8b", "token-factory", "my-deployment",
        )))
        rb = docs[2]
        assert rb["kind"] == "RoleBinding"
        assert rb["roleRef"]["name"] == "kv-atlas-benchmark-qwen3-8b-role"
        assert rb["subjects"][0]["name"] == "kv-atlas-benchmark-qwen3-8b-sa"


# ---------------------------------------------------------------------------
# DynamoGraphDeployment support
# ---------------------------------------------------------------------------


@pytest.fixture
def dgd_resource() -> dict:
    """DGD JSON matching hack/kubeadm/manifests/vllm-backend.yaml."""
    return {
        "apiVersion": "nvidia.com/v1alpha1",
        "kind": "DynamoGraphDeployment",
        "metadata": {
            "name": "qwen3-8b-backend",
            "namespace": "token-factory",
            "annotations": {
                "tokens.datarobot.com/gpu-type": "nvidia-gb10",
                "tokens.datarobot.com/model-name": "nvidia/Qwen3-8B-NVFP4",
            },
        },
        "spec": {
            "services": {
                "Frontend": {
                    "componentType": "frontend",
                    "replicas": 1,
                    "extraPodSpec": {
                        "mainContainer": {
                            "image": "nvcr.io/nvidia/ai-dynamo/vllm-runtime:0.9.1-cuda13",
                        }
                    },
                },
                "VllmWorker": {
                    "componentType": "worker",
                    "replicas": 1,
                    "multinode": {"nodeCount": 2},
                    "resources": {"limits": {"gpu": "1"}},
                    "extraPodSpec": {
                        "mainContainer": {
                            "image": "nvcr.io/nvidia/ai-dynamo/vllm-runtime:0.9.1-cuda13",
                            "command": ["python3", "-m", "dynamo.vllm"],
                            "args": [
                                "--model", "nvidia/Qwen3-8B-NVFP4",
                                "--tensor-parallel-size", "2",
                                "--max-model-len", "16384",
                                "--max-num-seqs", "16",
                                "--max-num-batched-tokens", "4096",
                                "--gpu-memory-utilization", "0.70",
                                "--enable-chunked-prefill",
                            ],
                        }
                    },
                },
            }
        },
    }


class TestParseDgdConfig:
    def test_extracts_model(self, dgd_resource):
        config = parse_dgd_config(dgd_resource)
        assert config["model"] == "nvidia/Qwen3-8B-NVFP4"

    def test_gpu_type_stripped(self, dgd_resource):
        config = parse_dgd_config(dgd_resource)
        assert config["gpu_type"] == "gb10"

    def test_gpu_count_from_tp_arg(self, dgd_resource):
        config = parse_dgd_config(dgd_resource)
        assert config["gpu_count"] == 2

    def test_vllm_args(self, dgd_resource):
        config = parse_dgd_config(dgd_resource)
        assert config["max_model_len"] == 16384
        assert config["max_num_seqs"] == 16
        assert config["max_num_batched_tokens"] == 4096

    def test_kv_cache_dtype_extracted(self, dgd_resource):
        """Test that --kv-cache-dtype is extracted from DGD args."""
        # Add --kv-cache-dtype fp8 to the worker args
        worker = dgd_resource["spec"]["services"]["VllmWorker"]
        worker["extraPodSpec"]["mainContainer"]["args"].extend(["--kv-cache-dtype", "fp8"])
        config = parse_dgd_config(dgd_resource)
        assert config["kv_cache_dtype"] == "fp8"

    def test_kv_cache_dtype_none_when_absent(self, dgd_resource):
        """Test that kv_cache_dtype is None when not specified."""
        config = parse_dgd_config(dgd_resource)
        assert config["kv_cache_dtype"] is None

    def test_port_defaults_to_8000(self, dgd_resource):
        config = parse_dgd_config(dgd_resource)
        assert config["port"] == 8000

    def test_frontend_service_name(self, dgd_resource):
        config = parse_dgd_config(dgd_resource)
        assert config["frontend_service_name"] == "qwen3-8b-backend-frontend"

    def test_model_from_annotation_fallback(self):
        dgd = {
            "metadata": {
                "name": "test",
                "annotations": {
                    "tokens.datarobot.com/model-name": "my-model",
                    "tokens.datarobot.com/gpu-type": "h100",
                },
            },
            "spec": {
                "services": {
                    "Worker": {
                        "componentType": "worker",
                        "extraPodSpec": {
                            "mainContainer": {
                                "command": ["python3", "-m", "dynamo.vllm"],
                                "args": [],
                            }
                        },
                    }
                }
            },
        }
        config = parse_dgd_config(dgd)
        assert config["model"] == "my-model"

    def test_gpu_count_from_multinode_without_tp_arg(self):
        dgd = {
            "metadata": {"name": "test", "annotations": {}},
            "spec": {
                "services": {
                    "Worker": {
                        "componentType": "worker",
                        "multinode": {"nodeCount": 4},
                        "resources": {"limits": {"gpu": "2"}},
                        "extraPodSpec": {
                            "mainContainer": {
                                "command": ["python3"],
                                "args": ["--model", "x"],
                            }
                        },
                    }
                }
            },
        }
        config = parse_dgd_config(dgd)
        assert config["gpu_count"] == 8  # 2 GPUs * 4 nodes

    def test_no_worker_service(self):
        dgd = {
            "metadata": {"name": "test", "annotations": {}},
            "spec": {"services": {"Frontend": {"componentType": "frontend"}}},
        }
        config = parse_dgd_config(dgd)
        assert config["model"] is None


class TestRenderRbacManifestsDGD:
    def test_dgd_role_api_group(self):
        docs = list(yaml.safe_load_all(render_rbac_manifests(
            "kv-atlas-benchmark-qwen3-8b", "token-factory", "my-dgd",
            resource_kind="DynamoGraphDeployment",
        )))
        role = docs[1]
        rule = role["rules"][0]
        assert rule["apiGroups"] == ["nvidia.com"]
        assert rule["resources"] == ["dynamographdeployments"]
        assert rule["resourceNames"] == ["my-dgd"]

    def test_deployment_role_unchanged(self):
        docs = list(yaml.safe_load_all(render_rbac_manifests(
            "kv-atlas-benchmark-qwen3-8b", "token-factory", "my-deploy",
            resource_kind="Deployment",
        )))
        role = docs[1]
        rule = role["rules"][0]
        assert rule["apiGroups"] == ["apps"]
        assert rule["resources"] == ["deployments"]


class TestRenderJobManifestDGD:
    @pytest.fixture
    def base_config(self):
        return {
            "model": "nvidia/Qwen3-8B-NVFP4",
            "gpu_type": "gb10",
            "gpu_count": 2,
            "max_model_len": 16384,
            "max_num_seqs": 16,
            "max_num_batched_tokens": 4096,
            "port": 8000,
        }

    def test_resource_kind_arg_for_dgd(self, base_config):
        manifest = render_job_manifest(
            config=base_config,
            namespace="token-factory",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=200,
            backend_url="http://backend:8000",
            deployment_name="my-dgd",
            resource_kind="DynamoGraphDeployment",
        )
        job = yaml.safe_load(manifest)
        args = job["spec"]["template"]["spec"]["containers"][0]["args"]
        assert "--resource-kind=DynamoGraphDeployment" in args
        assert "--deployment-name=my-dgd" in args

    def test_no_resource_kind_arg_for_deployment(self, base_config):
        manifest = render_job_manifest(
            config=base_config,
            namespace="token-factory",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=200,
            backend_url="http://backend:8000",
            deployment_name="my-deploy",
            resource_kind="Deployment",
        )
        job = yaml.safe_load(manifest)
        args = job["spec"]["template"]["spec"]["containers"][0]["args"]
        assert not any(a.startswith("--resource-kind=") for a in args)
        assert "--deployment-name=my-deploy" in args

    def test_kv_cache_dtype_passed_to_job(self, base_config):
        base_config["kv_cache_dtype"] = "fp8"
        manifest = render_job_manifest(
            config=base_config,
            namespace="token-factory",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=200,
            backend_url="http://backend:8000",
        )
        job = yaml.safe_load(manifest)
        args = job["spec"]["template"]["spec"]["containers"][0]["args"]
        assert "--kv-cache-dtype=fp8" in args

    def test_kv_cache_dtype_omitted_when_absent(self, base_config):
        manifest = render_job_manifest(
            config=base_config,
            namespace="token-factory",
            kv_atlas_image="img:latest",
            max_latency=500,
            num_prompts=200,
            backend_url="http://backend:8000",
        )
        job = yaml.safe_load(manifest)
        args = job["spec"]["template"]["spec"]["containers"][0]["args"]
        assert not any(a.startswith("--kv-cache-dtype=") for a in args)
