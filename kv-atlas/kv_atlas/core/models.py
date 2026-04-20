"""Data models for KV Atlas."""

from pydantic import BaseModel, computed_field


class ModelConfig(BaseModel):
    """Configuration for an LLM model."""

    model_id: str
    num_layers: int
    num_kv_heads: int
    head_dim: int
    num_params_b: float  # billions
    bits_per_param: int = 16  # BF16 default
    num_experts: int = 1  # >1 for MoE models
    architecture: str | None = None  # e.g., "Qwen2ForCausalLM"
    max_seq_len: int = 0  # Native context length from config
    release_date: str | None = None  # ISO date from HuggingFace createdAt
    kv_cache_dtype: str = "auto"  # "auto" (bf16), "fp8", "bf16", "fp16"

    @computed_field
    @property
    def weight_size_gib(self) -> float:
        """Estimated weight size in GiB."""
        return self.num_params_b * self.bits_per_param / 8

    @computed_field
    @property
    def kv_bytes_per_token(self) -> int:
        """KV cache bytes per token. FP8 uses 1 byte/element, BF16 uses 2."""
        bytes_per_element = 1 if self.kv_cache_dtype == "fp8" else 2
        return 2 * self.num_layers * self.num_kv_heads * self.head_dim * bytes_per_element

    @computed_field
    @property
    def is_moe(self) -> bool:
        """Whether this is a Mixture of Experts model."""
        return self.num_experts > 1


class GPUConfig(BaseModel):
    """GPU configuration."""

    gpu_type: str
    memory_gib: int
    gpu_count: int = 1

    @computed_field
    @property
    def total_memory_gib(self) -> int:
        """Total memory across all GPUs."""
        return self.memory_gib * self.gpu_count


class GPUSuggestion(BaseModel):
    """A GPU suggestion with fit status."""

    gpu_type: str
    memory_gib: int
    status: str  # "insufficient", "tight", "recommended"
    max_context: int | None = None
    is_current: bool = False


class MultiGPUSuggestion(BaseModel):
    """A multi-GPU configuration suggestion."""

    gpu_type: str
    gpu_count: int
    total_memory_gib: int
    max_context: int | None = None


class SimilarModel(BaseModel):
    """A similar model suggestion."""

    model_id: str
    params_b: float
    memory_gib: float
    category: str  # "quantized", "same_family", "similar_size", "related"
    quant_type: str | None = None
    fits: bool = True


class AnalysisResult(BaseModel):
    """Result of model analysis."""

    model: ModelConfig
    gpu: GPUConfig | None = None
    max_context: int | None = None
    utilization: float | None = None
    context_source: str = "derived"  # "derived" or "specified"
    memory_capacity_tokens: int | None = None  # Memory-based capacity (may exceed model limit)
    gpu_suggestions: list[GPUSuggestion] = []
    similar_models: list[SimilarModel] | None = None
    max_num_seqs: int | None = None
    kv_cache_gib: float | None = None
    vllm_command: str | None = None
