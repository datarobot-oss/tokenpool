"""Model recommendation logic."""

from dataclasses import dataclass

from .gpu_catalog import MULTI_GPU_CONFIGS, get_all_gpus_sorted, get_gpu_memory
from .memory import calculate_max_context, get_memory_requirements
from .models import GPUSuggestion, ModelConfig, MultiGPUSuggestion, SimilarModel

# Minimum context length threshold - below this, GPU is considered "tight"
MIN_CONTEXT_THRESHOLD = 2048


def _calculate_gpu_status(
    memory_gib: int,
    min_mem: int,
    max_context: int | None,
) -> tuple[str, int | None]:
    """Calculate GPU fit status based on memory and context.

    Args:
        memory_gib: GPU memory in GiB
        min_mem: Minimum required memory for model
        max_context: Calculated max context length

    Returns:
        Tuple of (status, max_context) where status is one of:
        - "insufficient": GPU memory below minimum
        - "tight": GPU fits but context < MIN_CONTEXT_THRESHOLD
        - "recommended": GPU fits with adequate context
    """
    if memory_gib < min_mem:
        return "insufficient", None

    if max_context is not None and max_context < MIN_CONTEXT_THRESHOLD:
        return "tight", max_context

    return "recommended", max_context


def get_gpu_suggestions(
    model: ModelConfig,
    current_gpu: str | None = None,
    utilization: float = 0.9,
) -> list[GPUSuggestion]:
    """Get GPU suggestions with fit status for a model.

    Args:
        model: Model configuration
        current_gpu: Currently selected GPU (will be marked)
        utilization: Assumed utilization for calculations

    Returns:
        List of GPU suggestions sorted by max context descending
    """
    min_mem, _ = get_memory_requirements(model)
    suggestions = []

    for gpu_type, memory_gib in get_all_gpus_sorted():
        max_ctx = calculate_max_context(memory_gib, utilization, model)
        status, max_ctx = _calculate_gpu_status(memory_gib, min_mem, max_ctx)

        is_current = bool(current_gpu and gpu_type.lower() == current_gpu.lower())
        suggestions.append(
            GPUSuggestion(
                gpu_type=gpu_type,
                memory_gib=memory_gib,
                status=status,
                max_context=max_ctx,
                is_current=is_current,
            )
        )

    # Sort by max context descending (None values go to end)
    suggestions.sort(key=lambda s: (-(s.max_context or 0), -s.memory_gib))

    return suggestions


def get_multi_gpu_suggestions(
    model: ModelConfig,
    utilization: float = 0.9,
) -> list[MultiGPUSuggestion]:
    """Get multi-GPU configuration suggestions.

    Args:
        model: Model configuration
        utilization: GPU memory utilization (0.0-1.0)

    Returns:
        List of MultiGPUSuggestion sorted by max context descending
    """
    suggestions = []

    for gpu_type, counts in MULTI_GPU_CONFIGS:
        mem_per_gpu = get_gpu_memory(gpu_type)
        if not mem_per_gpu:
            continue

        for count in counts:
            total_mem = mem_per_gpu * count
            max_ctx = calculate_max_context(mem_per_gpu, utilization, model, gpu_count=count)

            suggestions.append(
                MultiGPUSuggestion(
                    gpu_type=gpu_type,
                    gpu_count=count,
                    total_memory_gib=total_mem,
                    max_context=max_ctx,
                )
            )

    # Sort by max context descending
    suggestions.sort(key=lambda s: (-(s.max_context or 0), -s.total_memory_gib))

    return suggestions


def parse_model_id(model_id: str) -> tuple[str, str, float | None]:
    """Parse model ID to extract base name, architecture, and size.

    Returns:
        (base_name, architecture, size_in_billions)
    """
    # Common architectures
    arch_patterns = [
        ("qwen3", "qwen3"),
        ("qwen2.5", "qwen2"),
        ("qwen2", "qwen2"),
        ("qwen", "qwen"),
        ("llama-3.3", "llama"),
        ("llama-3.2", "llama"),
        ("llama-3.1", "llama"),
        ("llama-3", "llama"),
        ("llama-2", "llama"),
        ("llama", "llama"),
        ("mistral", "mistral"),
        ("mixtral", "mixtral"),
        ("deepseek", "deepseek"),
        ("phi-4", "phi"),
        ("phi-3", "phi"),
        ("gemma-2", "gemma"),
        ("gemma", "gemma"),
    ]

    model_lower = model_id.lower()
    architecture = "unknown"

    for pattern, arch in arch_patterns:
        if pattern in model_lower:
            architecture = arch
            break

    # Extract size (look for patterns like 8B, 70B, 0.6B)
    import re

    size_match = re.search(r"(\d+\.?\d*)[bB]", model_id)
    size = float(size_match.group(1)) if size_match else None

    # Base name (organization/model-name without size/variant)
    base_name = model_id.split("/")[-1] if "/" in model_id else model_id

    return base_name, architecture, size


def build_similar_models(
    model: ModelConfig,
    memory_budget_gib: float,
    quantized: list[dict] | None = None,
    same_family: list[dict] | None = None,
    similar_size: list[dict] | None = None,
    related: list[dict] | None = None,
) -> list[SimilarModel]:
    """Build list of similar model suggestions.

    Args:
        model: Original model configuration
        memory_budget_gib: Available memory budget
        quantized: Quantized versions from HuggingFace API
        same_family: Same family models from HuggingFace API
        similar_size: Similar size models from HuggingFace API
        related: Related models (base, fine-tunes) from HuggingFace API

    Returns:
        List of SimilarModel suggestions
    """
    results = []

    # Quantized versions
    # Calculate BF16 size from params (2 bytes per param) as baseline
    bf16_size = model.num_params_b * 2

    if quantized:
        for m in quantized[:5]:
            model_id = m.get("id", m.get("modelId", ""))
            # Detect quantization type and estimate size
            model_lower = model_id.lower()
            if "bnb-4bit" in model_lower or "int4" in model_lower or "4bit" in model_lower:
                quant = "int4"
                est_mem = bf16_size * 0.25  # 4-bit = 0.5 bytes/param
            elif "awq" in model_lower:
                quant = "AWQ"
                est_mem = bf16_size * 0.25  # AWQ is typically 4-bit
            elif "gptq" in model_lower:
                quant = "GPTQ"
                est_mem = bf16_size * 0.25  # GPTQ is typically 4-bit
            elif "exl2" in model_lower:
                quant = "EXL2"
                est_mem = bf16_size * 0.25  # EXL2 varies but assume ~4-bit
            elif "gguf" in model_lower:
                # GGUF can be various quants, try to detect
                if "q4" in model_lower:
                    quant = "GGUF-Q4"
                    est_mem = bf16_size * 0.25
                elif "q8" in model_lower:
                    quant = "GGUF-Q8"
                    est_mem = bf16_size * 0.5
                else:
                    quant = "GGUF"
                    est_mem = bf16_size * 0.3
            elif "fp8" in model_lower:
                quant = "FP8"
                est_mem = bf16_size * 0.5  # 8-bit = 1 byte/param
            elif "int8" in model_lower or "8bit" in model_lower:
                quant = "int8"
                est_mem = bf16_size * 0.5
            else:
                quant = "quantized"
                est_mem = bf16_size * 0.5  # Assume 8-bit if unknown

            results.append(
                SimilarModel(
                    model_id=model_id,
                    params_b=model.num_params_b,
                    memory_gib=est_mem,
                    category="quantized",
                    quant_type=quant,
                    fits=est_mem < memory_budget_gib,
                )
            )

    # Same family
    if same_family:
        for m in same_family[:6]:
            model_id = m.get("id", m.get("modelId", ""))
            # Try to extract params from safetensors metadata or estimate from name
            params_b = _estimate_params_from_model(m)
            est_mem = params_b * 2  # BF16

            results.append(
                SimilarModel(
                    model_id=model_id,
                    params_b=params_b,
                    memory_gib=est_mem,
                    category="same_family",
                    fits=est_mem < memory_budget_gib,
                )
            )

    # Similar size
    if similar_size:
        for m in similar_size[:5]:
            model_id = m.get("id", m.get("modelId", ""))
            _, arch, _ = parse_model_id(model_id)
            params_b = _estimate_params_from_model(m)
            est_mem = params_b * 2

            results.append(
                SimilarModel(
                    model_id=model_id,
                    params_b=params_b,
                    memory_gib=est_mem,
                    category="similar_size",
                    fits=est_mem < memory_budget_gib,
                )
            )

    # Related (base, fine-tunes)
    if related:
        for m in related[:5]:
            model_id = m.get("id", m.get("modelId", ""))
            params_b = _estimate_params_from_model(m) or model.num_params_b
            est_mem = params_b * 2

            results.append(
                SimilarModel(
                    model_id=model_id,
                    params_b=params_b,
                    memory_gib=est_mem,
                    category="related",
                    fits=est_mem < memory_budget_gib,
                )
            )

    return results


def _estimate_params_from_model(model_info: dict) -> float:
    """Estimate parameter count from model info."""
    # Try safetensors metadata
    safetensors = model_info.get("safetensors", {})
    if safetensors:
        total = safetensors.get("total", 0)
        if total:
            return total / 1e9

    # Try to extract from model ID
    model_id = model_info.get("id", model_info.get("modelId", ""))
    _, _, size = parse_model_id(model_id)
    if size:
        return size

    return 7.0  # Default fallback


# NIM GPU suggestion types
@dataclass
class NIMGPUSuggestion:
    """GPU suggestion for a NIM with certification info."""

    gpu_type: str
    memory_gib: int
    gpu_count: int
    status: str  # "recommended", "tight", "insufficient"
    max_context: int | None
    is_certified: bool = False
    certified_precision: str | None = None  # "FP8", "BF16", "INT4 AWQ"
    certified_profile: str | None = None  # "Throughput", "Latency"


def get_nim_gpu_suggestions(
    model: ModelConfig | None,
    certified_profiles: list | None,
    utilization: float = 0.9,
) -> tuple[list[NIMGPUSuggestion], list[NIMGPUSuggestion]]:
    """Get single and multi-GPU suggestions for a NIM with certification info.

    Args:
        model: Model configuration (from HuggingFace)
        certified_profiles: List of NIMCertifiedProfile from NIM catalog
        utilization: GPU memory utilization

    Returns:
        Tuple of (single_gpu_suggestions, multi_gpu_suggestions)
    """
    from .nim_catalog import NIMCertifiedProfile

    single_gpu = []
    multi_gpu = []

    # Build lookup for certified configs (case-insensitive) - store ALL profiles
    certified_single: dict[str, list[NIMCertifiedProfile]] = {}
    certified_multi: dict[tuple[str, int], list[NIMCertifiedProfile]] = {}

    if certified_profiles:
        for p in certified_profiles:
            if p.gpu_count == 1:
                key = p.gpu_type.lower()
                if key not in certified_single:
                    certified_single[key] = []
                certified_single[key].append(p)
            else:
                key = (p.gpu_type.lower(), p.gpu_count)
                if key not in certified_multi:
                    certified_multi[key] = []
                certified_multi[key].append(p)

    # Get memory requirements (based on BF16)
    min_mem = 0
    rec_mem = 0
    if model:
        min_mem, rec_mem = get_memory_requirements(model)

    def get_precision_weight_factor(precision: str) -> float:
        """Get weight size factor relative to BF16."""
        precision_lower = precision.lower()
        if "fp4" in precision_lower or "nvfp4" in precision_lower:
            return 0.25  # 4-bit = 25% of BF16
        elif "fp8" in precision_lower:
            return 0.5  # 8-bit = 50% of BF16
        elif "int4" in precision_lower or "awq" in precision_lower:
            return 0.25
        elif "int8" in precision_lower:
            return 0.5
        return 1.0  # BF16/FP16

    def calc_max_ctx_for_precision(
        memory_gib: int, precision: str, gpu_count: int = 1
    ) -> int | None:
        """Calculate max context adjusted for precision's weight size."""
        if not model:
            return None
        weight_factor = get_precision_weight_factor(precision)
        # Adjust model's effective weight size
        adjusted_weight_gib = model.weight_size_gib * weight_factor
        # Available memory for KV cache
        usable_mem = memory_gib * gpu_count * utilization
        kv_mem = usable_mem - adjusted_weight_gib
        if kv_mem <= 0:
            return None
        # KV cache per token (in GiB)
        kv_per_token_gib = model.kv_bytes_per_token / (1024**3)
        return int(kv_mem / kv_per_token_gib)

    # Single GPU options - create separate rows for each certified profile
    for gpu_type, memory_gib in get_all_gpus_sorted():
        certs = certified_single.get(gpu_type.lower(), [])

        if certs:
            # Create a row for each certified profile
            for cert in certs:
                max_ctx = calc_max_ctx_for_precision(memory_gib, cert.precision)
                if max_ctx and max_ctx > 0:
                    # Tight if max context < 2048 tokens
                    status = "tight" if max_ctx < 2048 else "recommended"
                else:
                    status = "insufficient"
                    max_ctx = None

                single_gpu.append(
                    NIMGPUSuggestion(
                        gpu_type=gpu_type,
                        memory_gib=memory_gib,
                        gpu_count=1,
                        status=status,
                        max_context=max_ctx,
                        is_certified=True,
                        certified_precision=cert.precision,
                        certified_profile=cert.profile,
                    )
                )
        else:
            # Non-certified GPU - show with BF16 calculation
            if model:
                if memory_gib < min_mem:
                    status = "insufficient"
                    max_ctx = None
                else:
                    max_ctx = calculate_max_context(memory_gib, utilization, model)
                    # Tight if max context < 2048 tokens
                    status = "tight" if max_ctx is None or max_ctx < 2048 else "recommended"
            else:
                status = "unknown"
                max_ctx = None

            single_gpu.append(
                NIMGPUSuggestion(
                    gpu_type=gpu_type,
                    memory_gib=memory_gib,
                    gpu_count=1,
                    status=status,
                    max_context=max_ctx,
                    is_certified=False,
                    certified_precision=None,
                    certified_profile=None,
                )
            )

    # Multi-GPU options - create separate rows for each certified profile
    for gpu_type, counts in MULTI_GPU_CONFIGS:
        from .gpu_catalog import get_gpu_memory

        mem_per_gpu = get_gpu_memory(gpu_type)
        if not mem_per_gpu:
            continue

        for count in counts:
            total_mem = mem_per_gpu * count
            key = (gpu_type.lower(), count)
            certs = certified_multi.get(key, [])

            if certs:
                # Create a row for each certified profile
                for cert in certs:
                    max_ctx = calc_max_ctx_for_precision(mem_per_gpu, cert.precision, count)
                    status = "recommended" if max_ctx and max_ctx > 0 else "insufficient"

                    multi_gpu.append(
                        NIMGPUSuggestion(
                            gpu_type=gpu_type,
                            memory_gib=total_mem,
                            gpu_count=count,
                            status=status,
                            max_context=max_ctx,
                            is_certified=True,
                            certified_precision=cert.precision,
                            certified_profile=cert.profile,
                        )
                    )
            else:
                # Non-certified config - show with BF16 calculation
                if model:
                    max_ctx = calculate_max_context(
                        mem_per_gpu, utilization, model, gpu_count=count
                    )
                    status = "recommended"
                else:
                    max_ctx = None
                    status = "unknown"

                multi_gpu.append(
                    NIMGPUSuggestion(
                        gpu_type=gpu_type,
                        memory_gib=total_mem,
                        gpu_count=count,
                        status=status,
                        max_context=max_ctx,
                        is_certified=False,
                        certified_precision=None,
                        certified_profile=None,
                    )
                )

    # Sort by max context descending (None values go to end)
    def sort_key(s: NIMGPUSuggestion) -> tuple[int, int]:
        # Primary: max_context descending (use 0 for None)
        # Secondary: memory descending (as tiebreaker)
        ctx = s.max_context if s.max_context else 0
        return (-ctx, -s.memory_gib)

    single_gpu.sort(key=sort_key)
    multi_gpu.sort(key=sort_key)

    return single_gpu, multi_gpu
