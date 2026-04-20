"""NVIDIA NIM catalog - maps HuggingFace models to NIM containers."""

from pydantic import BaseModel


class NIMCertifiedProfile(BaseModel):
    """NVIDIA-certified NIM profile with TensorRT-LLM optimization."""

    gpu_type: str  # e.g., "H100", "A100", "L40S"
    precision: str  # "FP8", "FP16", "INT4", "RTX"
    profile: str  # "Throughput", "Latency", "RTX"
    gpu_count: int


def _cert(gpu_type: str, precision: str, profile: str, gpu_count: int) -> NIMCertifiedProfile:
    """Helper to create NIMCertifiedProfile with positional args."""
    return NIMCertifiedProfile(
        gpu_type=gpu_type, precision=precision, profile=profile, gpu_count=gpu_count
    )


class NIMModel(BaseModel):
    """NVIDIA NIM model information."""

    nim_id: str  # e.g., "meta/llama-3.1-8b-instruct"
    name: str
    organization: str
    params_b: float
    hf_model_id: str | None = None  # Corresponding HuggingFace model ID
    tool_calling: bool = False
    lora_support: bool = False
    min_gpus: int = 1
    recommended_gpus: list[str] | None = None  # e.g., ["H100", "A100"]
    certified_profiles: list[NIMCertifiedProfile] = []


# Mapping from HuggingFace model patterns to NIM containers
# Key: lowercase pattern to match in HF model ID
# Value: NIMModel info
NIM_CATALOG: dict[str, NIMModel] = {
    # Llama 3.1 family
    "llama-3.1-8b": NIMModel(
        nim_id="meta/llama-3.1-8b-instruct",
        name="Llama 3.1 8B Instruct",
        organization="Meta",
        params_b=8.0,
        hf_model_id="meta-llama/Llama-3.1-8B-Instruct",
        tool_calling=True,
        lora_support=True,
        recommended_gpus=["H100", "A100", "L40S", "A10G"],
        certified_profiles=[
            # B200
            _cert("b200", "NVFP4", "Throughput", 1),
            _cert("b200", "NVFP4", "Latency", 2),
            _cert("b200", "FP8", "Throughput", 1),
            _cert("b200", "FP8", "Latency", 2),
            _cert("b200", "BF16", "Throughput", 1),
            _cert("b200", "BF16", "Latency", 2),
            # H200
            _cert("h200", "FP8", "Throughput", 1),
            _cert("h200", "FP8", "Latency", 2),
            _cert("h200", "BF16", "Throughput", 1),
            _cert("h200", "BF16", "Latency", 2),
            # GB200
            _cert("gb200", "NVFP4", "Throughput", 1),
            _cert("gb200", "NVFP4", "Latency", 2),
            _cert("gb200", "FP8", "Throughput", 1),
            _cert("gb200", "FP8", "Latency", 2),
            _cert("gb200", "BF16", "Throughput", 1),
            _cert("gb200", "BF16", "Latency", 2),
            # GH200 480GB
            _cert("gh200-480gb", "FP8", "Throughput", 1),
            _cert("gh200-480gb", "BF16", "Throughput", 1),
            # GH200 144GB
            _cert("gh200-144gb", "FP8", "Throughput", 1),
            _cert("gh200-144gb", "FP8", "Latency", 1),
            _cert("gh200-144gb", "BF16", "Throughput", 1),
            _cert("gh200-144gb", "BF16", "Latency", 1),
            # H100
            _cert("h100", "FP8", "Throughput", 1),
            _cert("h100", "FP8", "Latency", 2),
            _cert("h100", "BF16", "Throughput", 1),
            _cert("h100", "BF16", "Latency", 2),
            # A100 80GB
            _cert("a100-80gb", "BF16", "Throughput", 1),
            _cert("a100-80gb", "BF16", "Latency", 2),
            # A100 40GB
            _cert("a100-40gb", "BF16", "Throughput", 1),
            _cert("a100-40gb", "BF16", "Latency", 2),
            # L40S
            _cert("l40s", "FP8", "Throughput", 1),
            _cert("l40s", "FP8", "Latency", 2),
            _cert("l40s", "BF16", "Throughput", 1),
            _cert("l40s", "BF16", "Latency", 2),
            # A10G
            _cert("a10g", "BF16", "Throughput", 1),
            _cert("a10g", "BF16", "Throughput", 2),
            _cert("a10g", "BF16", "Latency", 4),
            # RTX
            _cert("rtx-4090", "INT4 AWQ", "Throughput", 1),
            _cert("rtx-5090", "INT4 AWQ", "Throughput", 1),
        ],
    ),
    "llama-3.1-70b": NIMModel(
        nim_id="meta/llama-3.1-70b-instruct",
        name="Llama 3.1 70B Instruct",
        organization="Meta",
        params_b=70.0,
        hf_model_id="meta-llama/Llama-3.1-70B-Instruct",
        tool_calling=True,
        lora_support=True,
        min_gpus=2,
        recommended_gpus=["H100", "A100"],
        certified_profiles=[
            # B200
            _cert("b200", "NVFP4", "Throughput", 1),
            _cert("b200", "NVFP4", "Latency", 2),
            _cert("b200", "FP8", "Throughput", 1),
            _cert("b200", "FP8", "Latency", 2),
            _cert("b200", "BF16", "Throughput", 1),
            _cert("b200", "BF16", "Latency", 2),
            # H200
            _cert("h200", "FP8", "Throughput", 1),
            _cert("h200", "FP8", "Latency", 2),
            _cert("h200", "BF16", "Throughput", 2),
            _cert("h200", "BF16", "Latency", 4),
            # GH200 480GB
            _cert("gh200-480gb", "FP8", "Throughput", 1),
            _cert("gh200-480gb", "FP8", "Latency", 1),
            # GH200 144GB
            _cert("gh200-144gb", "FP8", "Throughput", 1),
            _cert("gh200-144gb", "FP8", "Latency", 2),
            _cert("gh200-144gb", "BF16", "Throughput", 2),
            _cert("gh200-144gb", "BF16", "Latency", 2),
            # GB200
            _cert("gb200", "NVFP4", "Throughput", 1),
            _cert("gb200", "NVFP4", "Latency", 2),
            _cert("gb200", "FP8", "Throughput", 1),
            _cert("gb200", "FP8", "Latency", 2),
            _cert("gb200", "BF16", "Throughput", 1),
            _cert("gb200", "BF16", "Latency", 2),
            # H100
            _cert("h100", "FP8", "Throughput", 1),
            _cert("h100", "FP8", "Latency", 2),
            _cert("h100", "BF16", "Throughput", 2),
            _cert("h100", "BF16", "Latency", 8),
            # A100 80GB
            _cert("a100-80gb", "BF16", "Throughput", 2),
            _cert("a100-80gb", "BF16", "Latency", 8),
            # A100 40GB
            _cert("a100-40gb", "BF16", "Throughput", 4),
            _cert("a100-40gb", "BF16", "Latency", 8),
            # L40S
            _cert("l40s", "FP8", "Throughput", 2),
            _cert("l40s", "FP8", "Latency", 4),
            _cert("l40s", "BF16", "Throughput", 4),
            _cert("l40s", "BF16", "Latency", 4),
            # A10G
            _cert("a10g", "BF16", "Throughput", 8),
            _cert("a10g", "BF16", "Latency", 8),
        ],
    ),
    "llama-3.1-405b": NIMModel(
        nim_id="meta/llama-3.1-405b-instruct",
        name="Llama 3.1 405B Instruct",
        organization="Meta",
        params_b=405.0,
        hf_model_id="meta-llama/Llama-3.1-405B-Instruct",
        tool_calling=True,
        min_gpus=8,
        recommended_gpus=["H100", "H200"],
        certified_profiles=[
            # H100
            _cert("h100", "FP8", "Latency", 8),
            _cert("h100", "FP16", "Latency", 16),
            # A100
            _cert("a100-80gb", "PP16", "Latency", 16),
        ],
    ),
    # Llama 3.2 family
    "llama-3.2-1b": NIMModel(
        nim_id="meta/llama-3.2-1b-instruct",
        name="Llama 3.2 1B Instruct",
        organization="Meta",
        params_b=1.0,
        hf_model_id="meta-llama/Llama-3.2-1B-Instruct",
        tool_calling=True,
        lora_support=True,
        recommended_gpus=["H100", "A100", "L40S", "A10G", "RTX 4090"],
        certified_profiles=[
            # B200
            _cert("b200", "FP8", "Throughput", 1),
            _cert("b200", "FP8", "Latency", 2),
            _cert("b200", "BF16", "Throughput", 1),
            _cert("b200", "BF16", "Latency", 2),
            # H200
            _cert("h200", "FP8", "Throughput", 1),
            _cert("h200", "FP8", "Latency", 2),
            _cert("h200", "BF16", "Throughput", 1),
            _cert("h200", "BF16", "Latency", 2),
            # GH200 480GB
            _cert("gh200-480gb", "FP8", "Throughput", 1),
            _cert("gh200-480gb", "BF16", "Throughput", 1),
            # GH200 144GB
            _cert("gh200-144gb", "FP8", "Throughput", 1),
            _cert("gh200-144gb", "FP8", "Latency", 1),
            _cert("gh200-144gb", "BF16", "Throughput", 1),
            _cert("gh200-144gb", "BF16", "Latency", 1),
            # GB200
            _cert("gb200", "FP8", "Throughput", 1),
            _cert("gb200", "FP8", "Latency", 2),
            _cert("gb200", "BF16", "Throughput", 1),
            _cert("gb200", "BF16", "Latency", 2),
            # H100
            _cert("h100", "FP8", "Throughput", 1),
            _cert("h100", "FP8", "Latency", 2),
            _cert("h100", "BF16", "Throughput", 1),
            _cert("h100", "BF16", "Latency", 2),
            # A100 80GB
            _cert("a100-80gb", "BF16", "Throughput", 1),
            _cert("a100-80gb", "BF16", "Latency", 2),
            # A100 40GB
            _cert("a100-40gb", "BF16", "Throughput", 1),
            _cert("a100-40gb", "BF16", "Latency", 2),
            # L40S
            _cert("l40s", "FP8", "Throughput", 1),
            _cert("l40s", "FP8", "Latency", 2),
            _cert("l40s", "BF16", "Throughput", 1),
            _cert("l40s", "BF16", "Latency", 2),
            # A10G
            _cert("a10g", "BF16", "Throughput", 1),
            _cert("a10g", "BF16", "Latency", 2),
        ],
    ),
    "llama-3.2-3b": NIMModel(
        nim_id="meta/llama-3.2-3b-instruct",
        name="Llama 3.2 3B Instruct",
        organization="Meta",
        params_b=3.0,
        hf_model_id="meta-llama/Llama-3.2-3B-Instruct",
        tool_calling=True,
        lora_support=True,
        recommended_gpus=["H100", "A100", "L40S", "A10G"],
    ),
    # Llama 3.3 family
    "llama-3.3-70b": NIMModel(
        nim_id="meta/llama-3.3-70b-instruct",
        name="Llama 3.3 70B Instruct",
        organization="Meta",
        params_b=70.0,
        hf_model_id="meta-llama/Llama-3.3-70B-Instruct",
        tool_calling=True,
        lora_support=True,
        min_gpus=2,
        recommended_gpus=["H100", "A100"],
    ),
    # Mistral family
    "mistral-7b": NIMModel(
        nim_id="mistralai/mistral-7b-instruct-v0.3",
        name="Mistral 7B Instruct V0.3",
        organization="Mistral",
        params_b=7.0,
        hf_model_id="mistralai/Mistral-7B-Instruct-v0.3",
        tool_calling=True,
        lora_support=True,
        recommended_gpus=["H100", "A100", "L40S", "A10G"],
    ),
    "mistral-nemo": NIMModel(
        nim_id="nv-mistralai/mistral-nemo-12b-instruct",
        name="Mistral NeMo 12B Instruct",
        organization="Mistral",
        params_b=12.0,
        hf_model_id="mistralai/Mistral-Nemo-Instruct-2407",
        recommended_gpus=["H100", "A100", "L40S"],
    ),
    "mixtral-8x7b": NIMModel(
        nim_id="mistralai/mixtral-8x7b-instruct-v0-1",
        name="Mixtral 8x7B Instruct V0.1",
        organization="Mistral",
        params_b=46.7,
        hf_model_id="mistralai/Mixtral-8x7B-Instruct-v0.1",
        lora_support=True,
        min_gpus=2,
        recommended_gpus=["H100", "A100"],
    ),
    "mixtral-8x22b": NIMModel(
        nim_id="mistralai/mixtral-8x22b-instruct-v01",
        name="Mixtral 8x22B Instruct V0.1",
        organization="Mistral",
        params_b=141.0,
        hf_model_id="mistralai/Mixtral-8x22B-Instruct-v0.1",
        tool_calling=True,
        min_gpus=4,
        recommended_gpus=["H100", "A100"],
    ),
    # Qwen family
    "qwen-2.5-7b": NIMModel(
        nim_id="qwen/qwen-2.5-7b-instruct",
        name="Qwen2.5 7B Instruct",
        organization="Alibaba Cloud",
        params_b=7.0,
        hf_model_id="Qwen/Qwen2.5-7B-Instruct",
        recommended_gpus=["H100", "A100", "L40S", "A10G"],
    ),
    "qwen2.5-coder-32b": NIMModel(
        nim_id="qwen/qwen2.5-coder-32b-instruct",
        name="Qwen2.5 Coder 32B Instruct",
        organization="Alibaba Cloud",
        params_b=32.0,
        hf_model_id="Qwen/Qwen2.5-Coder-32B-Instruct",
        recommended_gpus=["H100", "A100"],
    ),
    # Gemma family
    "gemma-2-2b": NIMModel(
        nim_id="google/gemma-2-2b-instruct",
        name="Gemma 2 2B",
        organization="Google",
        params_b=2.0,
        hf_model_id="google/gemma-2-2b-it",
        recommended_gpus=["H100", "A100", "L40S", "A10G", "RTX 4090"],
    ),
    "gemma-2-9b": NIMModel(
        nim_id="google/gemma-2-9b-it",
        name="Gemma 2 9B",
        organization="Google",
        params_b=9.0,
        hf_model_id="google/gemma-2-9b-it",
        recommended_gpus=["H100", "A100", "L40S"],
    ),
    "gemma-3-1b": NIMModel(
        nim_id="google/gemma-3-1b-it",
        name="Gemma 3 1B Instruct",
        organization="Google",
        params_b=1.0,
        hf_model_id="google/gemma-3-1b-it",
        tool_calling=True,
        recommended_gpus=["H100", "A100", "L40S", "A10G", "RTX 4090"],
    ),
    # DeepSeek family
    "deepseek-r1": NIMModel(
        nim_id="deepseek-ai/deepseek-r1",
        name="DeepSeek R1",
        organization="DeepSeek",
        params_b=671.0,
        hf_model_id="deepseek-ai/DeepSeek-R1",
        min_gpus=8,
        recommended_gpus=["H100", "H200"],
    ),
    "deepseek-r1-distill-llama-8b": NIMModel(
        nim_id="deepseek-ai/deepseek-r1-distill-llama-8b",
        name="DeepSeek R1 Distill Llama 8B",
        organization="DeepSeek",
        params_b=8.0,
        hf_model_id="deepseek-ai/DeepSeek-R1-Distill-Llama-8B",
        recommended_gpus=["H100", "A100", "L40S", "RTX 4090"],
    ),
    "deepseek-r1-distill-llama-70b": NIMModel(
        nim_id="deepseek-ai/deepseek-r1-distill-llama-70b",
        name="DeepSeek R1 Distill Llama 70B",
        organization="DeepSeek",
        params_b=70.0,
        hf_model_id="deepseek-ai/DeepSeek-R1-Distill-Llama-70B",
        min_gpus=2,
        recommended_gpus=["H100", "A100"],
    ),
    "deepseek-r1-distill-qwen-32b": NIMModel(
        nim_id="deepseek-ai/deepseek-r1-distill-qwen-32b",
        name="DeepSeek R1 Distill Qwen 32B",
        organization="DeepSeek",
        params_b=32.0,
        hf_model_id="deepseek-ai/DeepSeek-R1-Distill-Qwen-32B",
        recommended_gpus=["H100", "A100"],
    ),
    # NVIDIA Nemotron family
    "nemotron-nano-4b": NIMModel(
        nim_id="nvidia/llama3.1-nemotron-nano-4b-v1.1",
        name="Llama 3.1 Nemotron Nano 4B V1.1",
        organization="NVIDIA",
        params_b=4.0,
        hf_model_id="nvidia/Llama-3.1-Nemotron-Nano-4B-v1.1",
        tool_calling=True,
        lora_support=True,
        recommended_gpus=["H100", "A100", "L40S", "A10G"],
    ),
    "nemotron-nano-8b": NIMModel(
        nim_id="nvidia/llama-3.1-nemotron-nano-8b-v1",
        name="Llama 3.1 Nemotron Nano 8B V1",
        organization="NVIDIA",
        params_b=8.0,
        hf_model_id="nvidia/Llama-3.1-Nemotron-Nano-8B-v1",
        tool_calling=True,
        recommended_gpus=["H100", "A100", "L40S"],
    ),
    "nemotron-70b": NIMModel(
        nim_id="nvidia/llama-3.1-nemotron-70b-instruct",
        name="Llama 3.1 Nemotron 70B Instruct",
        organization="NVIDIA",
        params_b=70.0,
        hf_model_id="nvidia/Llama-3.1-Nemotron-70B-Instruct-HF",
        min_gpus=2,
        recommended_gpus=["H100", "A100"],
    ),
    "nemotron-super-49b": NIMModel(
        nim_id="nvidia/llama-3.3-nemotron-super-49b-v1.5",
        name="Llama 3.3 Nemotron Super 49B V1.5",
        organization="NVIDIA",
        params_b=49.0,
        hf_model_id="nvidia/Llama-3.3-Nemotron-Super-49B-v1",
        tool_calling=True,
        lora_support=True,
        recommended_gpus=["H100", "A100"],
    ),
    # Phi family
    "phi-3-mini": NIMModel(
        nim_id="microsoft/phi-3-mini-4k-instruct",
        name="Phi 3 Mini 4K Instruct",
        organization="Microsoft",
        params_b=3.8,
        hf_model_id="microsoft/Phi-3-mini-4k-instruct",
        recommended_gpus=["H100", "A100", "L40S", "A10G", "RTX 4090"],
    ),
    "phi-4-mini": NIMModel(
        nim_id="microsoft/phi-4-mini-instruct",
        name="Phi 4 Mini Instruct",
        organization="Microsoft",
        params_b=3.8,
        hf_model_id="microsoft/Phi-4-mini-instruct",
        tool_calling=True,
        recommended_gpus=["H100", "A100", "L40S", "A10G"],
    ),
    # Code Llama family
    "codellama-13b": NIMModel(
        nim_id="meta/codellama-13b-instruct",
        name="Code Llama 13B Instruct",
        organization="Meta",
        params_b=13.0,
        hf_model_id="codellama/CodeLlama-13b-Instruct-hf",
        recommended_gpus=["H100", "A100", "L40S"],
    ),
    "codellama-34b": NIMModel(
        nim_id="meta/codellama-34b-instruct",
        name="Code Llama 34B Instruct",
        organization="Meta",
        params_b=34.0,
        hf_model_id="codellama/CodeLlama-34b-Instruct-hf",
        recommended_gpus=["H100", "A100"],
    ),
    "codellama-70b": NIMModel(
        nim_id="meta/codellama-70b-instruct",
        name="Code Llama 70B Instruct",
        organization="Meta",
        params_b=70.0,
        hf_model_id="codellama/CodeLlama-70b-Instruct-hf",
        min_gpus=2,
        recommended_gpus=["H100", "A100"],
    ),
}


def find_nim_for_model(model_id: str) -> NIMModel | None:
    """Find a matching NIM for a HuggingFace model ID."""
    model_lower = model_id.lower()

    for pattern, nim in NIM_CATALOG.items():
        if pattern in model_lower:
            return nim

    return None


def get_nim_by_id(nim_id: str) -> NIMModel | None:
    """Get a NIM by its container ID."""
    nim_lower = nim_id.lower()
    for nim in NIM_CATALOG.values():
        if nim.nim_id.lower() == nim_lower:
            return nim
    return None


def get_all_nims() -> list[NIMModel]:
    """Get all available NIMs."""
    # Deduplicate by nim_id
    seen = set()
    result = []
    for nim in NIM_CATALOG.values():
        if nim.nim_id not in seen:
            seen.add(nim.nim_id)
            result.append(nim)
    return sorted(result, key=lambda x: x.params_b)


def generate_nim_docker_command(
    nim: NIMModel,
    gpu_count: int = 1,
    port: int = 8000,
) -> str:
    """Generate docker run command for a NIM."""
    gpus = f'"device={",".join(str(i) for i in range(gpu_count))}"' if gpu_count > 1 else "all"

    cmd = f"""docker run --rm --gpus {gpus} \\
  -e NGC_API_KEY=$NGC_API_KEY \\
  -p {port}:8000 \\
  nvcr.io/nim/{nim.nim_id}:latest"""

    return cmd


def _get_nim_family(nim_id: str) -> str | None:
    """Extract model family from NIM ID."""
    nim_lower = nim_id.lower()
    for pattern in ["llama", "mistral", "mixtral", "qwen", "gemma", "phi", "nemotron", "deepseek"]:
        if pattern in nim_lower:
            return pattern
    return None


def get_similar_nims(nim: NIMModel, limit: int = 5) -> list[NIMModel]:
    """Get similar NIMs (same family, different sizes)."""
    results = []
    seen = {nim.nim_id}

    family = _get_nim_family(nim.nim_id)
    if not family:
        return results

    # Find other NIMs in same family
    for other in get_all_nims():
        if other.nim_id in seen:
            continue
        if family in other.nim_id.lower():
            results.append(other)
            seen.add(other.nim_id)
            if len(results) >= limit:
                break

    # Sort by params (smaller first, then larger)
    results.sort(key=lambda x: abs(x.params_b - nim.params_b))
    return results[:limit]
