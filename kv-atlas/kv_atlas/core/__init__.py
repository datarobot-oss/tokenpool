"""Core business logic for KV Atlas."""

from .gpu_catalog import GPU_CATALOG, get_gpu_memory
from .memory import (
    calculate_max_context,
    calculate_required_utilization,
    get_memory_requirements,
)
from .models import (
    AnalysisResult,
    GPUConfig,
    GPUSuggestion,
    ModelConfig,
    MultiGPUSuggestion,
    SimilarModel,
)

__all__ = [
    "AnalysisResult",
    "GPUConfig",
    "GPUSuggestion",
    "ModelConfig",
    "MultiGPUSuggestion",
    "SimilarModel",
    "GPU_CATALOG",
    "get_gpu_memory",
    "calculate_max_context",
    "calculate_required_utilization",
    "get_memory_requirements",
]
