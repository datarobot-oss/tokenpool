"""Memory calculation functions."""

import math

from .models import ModelConfig


def calculate_max_context(
    gpu_memory_gib: int,
    utilization: float,
    model: ModelConfig,
    gpu_count: int = 1,
) -> int:
    """Calculate maximum context length given GPU memory constraints.

    With tensor parallelism (TP), both model weights and KV cache are sharded
    across GPUs. This means:
    - Total usable memory = gpu_memory × gpu_count × utilization
    - Weight memory = total weights (sharded once across all GPUs)
    - KV memory per token = kv_bytes_per_token (sharded once across all GPUs)

    Args:
        gpu_memory_gib: Memory per GPU in GiB
        utilization: GPU memory utilization (0.0-1.0)
        model: Model configuration
        gpu_count: Number of GPUs (tensor parallelism)

    Returns:
        Maximum context length in tokens
    """
    # Total usable memory across all GPUs
    total_usable_gib = gpu_memory_gib * gpu_count * utilization

    # Weight memory (with TP, weights are sharded - stored once total)
    weight_gib = model.weight_size_gib

    # KV cache budget
    kv_budget_gib = total_usable_gib - weight_gib
    if kv_budget_gib <= 0:
        return 0

    # KV cache per token (with TP, KV is sharded - stored once total)
    kv_per_token_gib = model.kv_bytes_per_token / (1024**3)

    # Max context
    max_context = int(kv_budget_gib / kv_per_token_gib)

    return max(0, max_context)


def calculate_required_utilization(
    gpu_memory_gib: int,
    model: ModelConfig,
    target_context: int,
    gpu_count: int = 1,
    max_num_seqs: int = 1,
) -> float:
    """Calculate required GPU memory utilization for a target context length.

    Args:
        gpu_memory_gib: Memory per GPU in GiB
        model: Model configuration
        target_context: Target context length in tokens
        gpu_count: Number of GPUs (tensor parallelism)
        max_num_seqs: Number of concurrent sequences to support

    Returns:
        Required utilization (0.0-0.95), rounded up to nearest 0.05
    """
    total_gpu_gib = gpu_memory_gib * gpu_count

    # Weight memory (sharded with TP)
    weight_gib = model.weight_size_gib

    # KV cache for all sequences at full context (sharded with TP)
    kv_per_token_gib = model.kv_bytes_per_token / (1024**3)
    kv_gib = max_num_seqs * target_context * kv_per_token_gib

    # Total memory needed
    memory_needed = weight_gib + kv_gib

    # Calculate utilization
    utilization = memory_needed / total_gpu_gib

    # Round up to nearest 0.05 for safety
    utilization = math.ceil(utilization * 20) / 20

    return max(0.1, min(0.95, utilization))


def calculate_kv_cache_gib(
    gpu_memory_gib: int,
    utilization: float,
    model: ModelConfig,
    gpu_count: int = 1,
) -> float:
    """Calculate total KV cache budget in GiB.

    Args:
        gpu_memory_gib: Memory per GPU in GiB
        utilization: GPU memory utilization (0.0-1.0)
        model: Model configuration
        gpu_count: Number of GPUs (tensor parallelism)

    Returns:
        KV cache budget in GiB (0.0 if weights exceed usable memory)
    """
    total_usable_gib = gpu_memory_gib * gpu_count * utilization
    kv_budget_gib = total_usable_gib - model.weight_size_gib
    return max(0.0, kv_budget_gib)


def calculate_max_num_seqs(
    gpu_memory_gib: int,
    utilization: float,
    model: ModelConfig,
    max_context: int,
    gpu_count: int = 1,
) -> int:
    """Calculate maximum number of concurrent sequences.

    This is the number of sequences that can fit in GPU memory at full
    context length: floor(kv_budget / (max_context * kv_bytes_per_token)).

    Args:
        gpu_memory_gib: Memory per GPU in GiB
        utilization: GPU memory utilization (0.0-1.0)
        model: Model configuration
        max_context: Maximum context length in tokens
        gpu_count: Number of GPUs (tensor parallelism)

    Returns:
        Maximum number of concurrent sequences
    """
    if max_context <= 0:
        return 0

    kv_budget_gib = calculate_kv_cache_gib(
        gpu_memory_gib, utilization, model, gpu_count
    )
    if kv_budget_gib <= 0:
        return 0

    kv_per_token_gib = model.kv_bytes_per_token / (1024**3)
    kv_per_seq_gib = max_context * kv_per_token_gib

    return max(1, int(kv_budget_gib / kv_per_seq_gib))


def get_memory_requirements(model: ModelConfig) -> tuple[int, int]:
    """Get minimum and recommended memory requirements for a model.

    Returns:
        (minimum_gib, recommended_gib)
    """
    weight_gib = model.weight_size_gib

    # Minimum: weights + 20% overhead
    min_gib = int(weight_gib * 1.2)

    # Recommended: weights + overhead + ~4K context headroom
    kv_for_4k = (4096 * model.kv_bytes_per_token) / (1024 * 1024 * 1024)
    rec_gib = int(weight_gib * 1.3 + kv_for_4k)

    return min_gib, rec_gib
