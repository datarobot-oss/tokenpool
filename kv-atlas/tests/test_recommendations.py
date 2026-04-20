"""Tests for recommendation logic."""

import pytest

from kv_atlas.core.models import ModelConfig
from kv_atlas.core.recommendations import (
    get_gpu_suggestions,
    get_multi_gpu_suggestions,
    parse_model_id,
    build_similar_models,
    NIMGPUSuggestion,
    get_nim_gpu_suggestions,
)
from kv_atlas.core.nim_catalog import NIMCertifiedProfile


@pytest.fixture
def qwen3_8b() -> ModelConfig:
    """Qwen3-8B model config."""
    return ModelConfig(
        model_id="Qwen/Qwen3-8B",
        num_layers=36,
        num_kv_heads=8,
        head_dim=128,
        num_params_b=8.0,
        bits_per_param=16,
    )


@pytest.fixture
def llama_70b() -> ModelConfig:
    """Llama-70B model config."""
    return ModelConfig(
        model_id="meta-llama/Llama-3.1-70B-Instruct",
        num_layers=80,
        num_kv_heads=8,
        head_dim=128,
        num_params_b=70.0,
        bits_per_param=16,
    )


class TestGetGPUSuggestions:
    def test_returns_sorted_by_context(self, qwen3_8b: ModelConfig):
        """Test GPU suggestions are sorted by max context descending."""
        suggestions = get_gpu_suggestions(qwen3_8b)

        # Should have suggestions
        assert len(suggestions) > 0

        # Should be sorted by max_context descending (excluding None)
        contexts = [s.max_context for s in suggestions if s.max_context is not None]
        assert contexts == sorted(contexts, reverse=True)

    def test_status_classification(self, qwen3_8b: ModelConfig):
        """Test correct status classification."""
        suggestions = get_gpu_suggestions(qwen3_8b)

        # Find H100 - should be recommended
        h100 = next((s for s in suggestions if s.gpu_type.lower() == "h100"), None)
        assert h100 is not None
        assert h100.status == "recommended"
        assert h100.max_context is not None and h100.max_context > 2048

    def test_large_model_shows_insufficient(self, llama_70b: ModelConfig):
        """Test that small GPUs show insufficient for large models."""
        suggestions = get_gpu_suggestions(llama_70b)

        # Find T4 (16GB) - should be insufficient for 70B
        t4 = next((s for s in suggestions if s.gpu_type.lower() == "t4"), None)
        if t4:
            assert t4.status == "insufficient"
            assert t4.max_context is None

    def test_current_gpu_marked(self, qwen3_8b: ModelConfig):
        """Test that current GPU is marked."""
        suggestions = get_gpu_suggestions(qwen3_8b, current_gpu="h100")

        h100 = next((s for s in suggestions if s.gpu_type.lower() == "h100"), None)
        assert h100 is not None
        assert h100.is_current is True

        # Others should not be marked current
        non_current = [s for s in suggestions if s.gpu_type.lower() != "h100"]
        assert all(s.is_current is False for s in non_current)


class TestGetMultiGPUSuggestions:
    def test_returns_multi_gpu_configs(self, llama_70b: ModelConfig):
        """Test multi-GPU suggestions."""
        suggestions = get_multi_gpu_suggestions(llama_70b)

        assert len(suggestions) > 0

        # Should include multi-GPU configs
        counts = [s.gpu_count for s in suggestions]
        assert any(c > 1 for c in counts)

    def test_sorted_by_context(self, llama_70b: ModelConfig):
        """Test sorted by max context descending."""
        suggestions = get_multi_gpu_suggestions(llama_70b)

        contexts = [s.max_context for s in suggestions if s.max_context]
        assert contexts == sorted(contexts, reverse=True)

    def test_returns_typed_model(self, qwen3_8b: ModelConfig):
        """Test returns MultiGPUSuggestion instances."""
        from kv_atlas.core.models import MultiGPUSuggestion

        suggestions = get_multi_gpu_suggestions(qwen3_8b)

        assert len(suggestions) > 0
        assert all(isinstance(s, MultiGPUSuggestion) for s in suggestions)


class TestParseModelId:
    def test_qwen_family(self):
        """Test Qwen family detection."""
        base, arch, size = parse_model_id("Qwen/Qwen3-8B")
        assert arch == "qwen3"
        assert size == 8.0

    def test_llama_family(self):
        """Test Llama family detection."""
        base, arch, size = parse_model_id("meta-llama/Llama-3.1-70B-Instruct")
        assert arch == "llama"
        assert size == 70.0

    def test_mistral_family(self):
        """Test Mistral family detection."""
        base, arch, size = parse_model_id("mistralai/Mistral-7B-Instruct-v0.3")
        assert arch == "mistral"
        assert size == 7.0

    def test_deepseek_family(self):
        """Test DeepSeek family detection."""
        base, arch, size = parse_model_id("deepseek-ai/DeepSeek-V3")
        assert arch == "deepseek"
        assert size is None  # No size in this model name

    def test_decimal_size(self):
        """Test decimal size parsing."""
        base, arch, size = parse_model_id("Qwen/Qwen2.5-0.5B-Instruct")
        assert size == 0.5


class TestBuildSimilarModels:
    def test_quantized_models(self, qwen3_8b: ModelConfig):
        """Test quantized model suggestions."""
        quantized = [
            {"id": "Qwen/Qwen3-8B-AWQ"},
            {"id": "Qwen/Qwen3-8B-GPTQ"},
        ]

        result = build_similar_models(
            qwen3_8b,
            memory_budget_gib=80.0,
            quantized=quantized,
        )

        assert len(result) == 2
        assert all(s.category == "quantized" for s in result)
        assert any(s.quant_type == "AWQ" for s in result)
        assert any(s.quant_type == "GPTQ" for s in result)

    def test_same_family_models(self, qwen3_8b: ModelConfig):
        """Test same family model suggestions."""
        same_family = [
            {"id": "Qwen/Qwen3-14B", "safetensors": {"total": 14_000_000_000}},
            {"id": "Qwen/Qwen3-32B", "safetensors": {"total": 32_000_000_000}},
        ]

        result = build_similar_models(
            qwen3_8b,
            memory_budget_gib=80.0,
            same_family=same_family,
        )

        assert len(result) == 2
        assert all(s.category == "same_family" for s in result)

    def test_fits_calculation(self, qwen3_8b: ModelConfig):
        """Test fits calculation based on memory budget."""
        quantized = [
            {"id": "Qwen/Qwen3-8B-AWQ"},  # Should fit - 4-bit
        ]
        same_family = [
            {"id": "Qwen/Qwen3-72B", "safetensors": {"total": 72_000_000_000}},  # Won't fit
        ]

        result = build_similar_models(
            qwen3_8b,
            memory_budget_gib=20.0,  # Only 20GB budget
            quantized=quantized,
            same_family=same_family,
        )

        awq = next((s for s in result if "AWQ" in s.model_id), None)
        assert awq is not None
        assert awq.fits is True  # 4-bit should fit in 20GB

        large = next((s for s in result if "72B" in s.model_id), None)
        assert large is not None
        assert large.fits is False  # 72B won't fit in 20GB


class TestGetNIMGPUSuggestions:
    def test_certified_profiles_included(self, qwen3_8b: ModelConfig):
        """Test that certified profiles are included in suggestions."""
        certified = [
            NIMCertifiedProfile(gpu_type="h100", precision="FP8", profile="Throughput", gpu_count=1),
            NIMCertifiedProfile(gpu_type="h100", precision="BF16", profile="Latency", gpu_count=2),
        ]

        single, multi = get_nim_gpu_suggestions(qwen3_8b, certified)

        # Should have H100 FP8 in single GPU
        h100_fp8 = [s for s in single if s.gpu_type.lower() == "h100" and s.certified_precision == "FP8"]
        assert len(h100_fp8) > 0
        assert h100_fp8[0].is_certified is True

        # Should have H100 BF16 in multi GPU
        h100_multi = [s for s in multi if s.gpu_type.lower() == "h100" and s.gpu_count == 2]
        assert len(h100_multi) > 0

    def test_non_certified_gpus_included(self, qwen3_8b: ModelConfig):
        """Test that non-certified GPUs are still included."""
        certified = [
            NIMCertifiedProfile(gpu_type="h100", precision="FP8", profile="Throughput", gpu_count=1),
        ]

        single, _ = get_nim_gpu_suggestions(qwen3_8b, certified)

        # A100 is not certified but should still be included
        a100 = [s for s in single if "a100" in s.gpu_type.lower()]
        assert len(a100) > 0
        # Non-certified should have is_certified=False
        assert all(s.is_certified is False for s in a100)

    def test_sorted_by_context(self, qwen3_8b: ModelConfig):
        """Test suggestions sorted by max context descending."""
        single, multi = get_nim_gpu_suggestions(qwen3_8b, [])

        # Filter to only those with max_context
        single_with_ctx = [s for s in single if s.max_context is not None]
        multi_with_ctx = [s for s in multi if s.max_context is not None]

        if single_with_ctx:
            contexts = [s.max_context for s in single_with_ctx]
            assert contexts == sorted(contexts, reverse=True)

        if multi_with_ctx:
            contexts = [s.max_context for s in multi_with_ctx]
            assert contexts == sorted(contexts, reverse=True)
