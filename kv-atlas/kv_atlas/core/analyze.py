"""Shared model analysis logic for CLI and Lambda."""

import httpx

from ..clients.huggingface import HuggingFaceClient, fetch_similar_models
from .gpu_catalog import get_gpu_memory
from .memory import (
    calculate_kv_cache_gib,
    calculate_max_context,
    calculate_max_num_seqs,
    calculate_required_utilization,
)
from .models import AnalysisResult, GPUConfig
from .recommendations import build_similar_models, get_gpu_suggestions


async def analyze_model(
    model_id: str,
    http_client: httpx.AsyncClient,
    gpu_type: str | None = None,
    gpu_count: int = 1,
    utilization: float | None = None,
    max_model_len: int | None = None,
    max_num_seqs: int | None = None,
    suggest_similar: bool = True,
    kv_cache_dtype: str = "auto",
) -> AnalysisResult:
    """Analyze a model and return configuration recommendations.

    Two modes when --max-len is specified:
    - --max-num-seqs given: compute minimum utilization for that many sequences
    - --util given (or default): compute max_num_seqs from KV budget

    Args:
        model_id: HuggingFace model ID
        http_client: Async HTTP client for API calls
        gpu_type: GPU type (e.g., "h100", "a100-80gb")
        gpu_count: Number of GPUs for tensor parallelism
        utilization: Target GPU memory utilization (0.1-0.95), or None for default
        max_model_len: Override max context length
        max_num_seqs: Fixed number of concurrent sequences (computes utilization)
        suggest_similar: Whether to fetch similar model suggestions

    Returns:
        AnalysisResult with model config, GPU suggestions, and context info

    Raises:
        httpx.HTTPStatusError: If model not found or API error
        ValueError: If invalid GPU type or conflicting options
    """
    if utilization is not None and max_num_seqs is not None:
        raise ValueError("Cannot specify both --util and --max-num-seqs")

    hf_client = HuggingFaceClient(http_client)

    # Fetch model config
    model = await hf_client.fetch_model_config(model_id)

    # Apply KV cache dtype override
    if kv_cache_dtype != "auto":
        model = model.model_copy(update={"kv_cache_dtype": kv_cache_dtype})

    # GPU configuration
    gpu = None
    max_context = None
    memory_capacity_tokens = None
    default_utilization = 0.9
    final_utilization = utilization if utilization is not None else default_utilization
    final_max_num_seqs = None
    context_source = "derived"

    if gpu_type:
        gpu_memory = get_gpu_memory(gpu_type)
        if not gpu_memory:
            raise ValueError(f"Unknown GPU type: {gpu_type}")

        gpu = GPUConfig(gpu_type=gpu_type, memory_gib=gpu_memory, gpu_count=gpu_count)

        if max_model_len:
            max_context = max_model_len
            context_source = "specified"

            if max_num_seqs is not None:
                # Mode 1: max_num_seqs given → compute required utilization
                final_max_num_seqs = max_num_seqs
                final_utilization = calculate_required_utilization(
                    gpu_memory, model, max_model_len, gpu_count, max_num_seqs
                )
            else:
                # Mode 2: util given (or default) → compute max_num_seqs
                final_max_num_seqs = calculate_max_num_seqs(
                    gpu_memory, final_utilization, model, max_context, gpu_count
                )
        else:
            # Derive context from utilization
            memory_capacity = calculate_max_context(
                gpu_memory, final_utilization, model, gpu_count
            )
            memory_capacity_tokens = memory_capacity
            model_max = model.max_seq_len

            # Cap to model's max_position_embeddings if set
            if model_max > 0 and memory_capacity > model_max:
                max_context = model_max
            else:
                max_context = memory_capacity

            if max_num_seqs is not None:
                final_max_num_seqs = max_num_seqs
            else:
                final_max_num_seqs = calculate_max_num_seqs(
                    gpu_memory, final_utilization, model, max_context, gpu_count
                )

    # Compute kv_cache_gib when GPU and utilization are known
    kv_cache_gib = None
    if gpu:
        kv_cache_gib = calculate_kv_cache_gib(
            gpu.memory_gib, final_utilization, model, gpu_count
        )

    # GPU suggestions
    gpu_suggestions = get_gpu_suggestions(model, current_gpu=gpu_type)

    # Similar models (only if GPU specified and enabled)
    similar_models = None
    if gpu and suggest_similar:
        try:
            similar_data = await fetch_similar_models(hf_client, model)
            usable_mem = gpu.total_memory_gib * final_utilization
            similar_models = build_similar_models(model, usable_mem, **similar_data)
        except Exception:
            pass  # Non-critical

    return AnalysisResult(
        model=model,
        gpu=gpu,
        max_context=max_context,
        utilization=final_utilization,
        context_source=context_source,
        memory_capacity_tokens=memory_capacity_tokens,
        max_num_seqs=final_max_num_seqs,
        kv_cache_gib=kv_cache_gib,
        gpu_suggestions=gpu_suggestions,
        similar_models=similar_models,
    )
