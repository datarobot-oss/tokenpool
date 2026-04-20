"""Tests for memory calculation functions."""

import pytest

from kv_atlas.core.memory import (
    calculate_max_context,
    calculate_required_utilization,
    get_memory_requirements,
)
from kv_atlas.core.models import ModelConfig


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
        num_experts=1,
    )


@pytest.fixture
def mixtral_8x7b() -> ModelConfig:
    """Mixtral-8x7B MoE model config."""
    return ModelConfig(
        model_id="mistralai/Mixtral-8x7B-v0.1",
        num_layers=32,
        num_kv_heads=8,
        head_dim=128,
        num_params_b=46.7,
        bits_per_param=16,
        num_experts=8,
    )


class TestKVBytesPerToken:
    def test_qwen3_8b(self, qwen3_8b: ModelConfig):
        """Test KV bytes calculation via model property."""
        expected = 2 * 36 * 8 * 128 * 2  # 2 * layers * kv_heads * head_dim * 2 bytes
        assert qwen3_8b.kv_bytes_per_token == expected

    def test_llama_70b(self):
        """Test KV bytes for Llama-70B (GQA with 8 KV heads)."""
        # Llama-70B: 80 layers, 8 KV heads, 128 head dim
        expected = 2 * 80 * 8 * 128 * 2
        model = ModelConfig(
            model_id="meta-llama/Llama-70B",
            num_layers=80,
            num_kv_heads=8,
            head_dim=128,
            num_params_b=70.0,
        )
        assert model.kv_bytes_per_token == expected

    def test_fp8_kv_cache_halves_bytes(self, qwen3_8b: ModelConfig):
        """Test that FP8 KV cache uses half the bytes of BF16."""
        bf16_bytes = qwen3_8b.kv_bytes_per_token
        fp8_model = qwen3_8b.model_copy(update={"kv_cache_dtype": "fp8"})
        assert fp8_model.kv_bytes_per_token == bf16_bytes // 2

    def test_auto_kv_cache_uses_bf16(self, qwen3_8b: ModelConfig):
        """Test that auto (default) KV cache dtype uses BF16 sizing."""
        assert qwen3_8b.kv_cache_dtype == "auto"
        expected = 2 * 36 * 8 * 128 * 2  # BF16: 2 bytes per element
        assert qwen3_8b.kv_bytes_per_token == expected


class TestMaxContext:
    def test_qwen3_8b_on_h100(self, qwen3_8b: ModelConfig):
        """Test max context calculation for Qwen3-8B on H100."""
        max_ctx = calculate_max_context(
            gpu_memory_gib=80,
            utilization=0.9,
            model=qwen3_8b,
            gpu_count=1,
        )
        # 8B model on 80GB H100 at 90% util should have very large context
        # (80 * 0.9 - 16 weights) / (147456 bytes/token) * 1024^3 ~ 400k tokens
        assert max_ctx >= 100_000
        assert max_ctx <= 500_000

    def test_qwen3_8b_on_a100_40gb(self, qwen3_8b: ModelConfig):
        """Test max context on smaller GPU."""
        max_ctx = calculate_max_context(
            gpu_memory_gib=40,
            utilization=0.9,
            model=qwen3_8b,
            gpu_count=1,
        )
        # 8B model on 40GB should still have substantial context
        assert max_ctx >= 50_000
        assert max_ctx <= 200_000

    def test_multi_gpu_increases_context(self, qwen3_8b: ModelConfig):
        """Test that more GPUs allow more context."""
        ctx_1gpu = calculate_max_context(80, 0.9, qwen3_8b, gpu_count=1)
        ctx_2gpu = calculate_max_context(80, 0.9, qwen3_8b, gpu_count=2)
        ctx_4gpu = calculate_max_context(80, 0.9, qwen3_8b, gpu_count=4)

        assert ctx_2gpu > ctx_1gpu
        assert ctx_4gpu > ctx_2gpu

    def test_fp8_kv_cache_doubles_context(self, qwen3_8b: ModelConfig):
        """Test that FP8 KV cache roughly doubles max context."""
        bf16_ctx = calculate_max_context(80, 0.9, qwen3_8b, gpu_count=1)
        fp8_model = qwen3_8b.model_copy(update={"kv_cache_dtype": "fp8"})
        fp8_ctx = calculate_max_context(80, 0.9, fp8_model, gpu_count=1)
        # FP8 should roughly double context (not exactly due to fixed weight overhead)
        assert fp8_ctx > bf16_ctx * 1.8

    def test_moe_overhead(self, mixtral_8x7b: ModelConfig):
        """Test that MoE models produce valid context."""
        max_ctx = calculate_max_context(
            gpu_memory_gib=80,
            utilization=0.9,
            model=mixtral_8x7b,
            gpu_count=2,  # Need 2 GPUs for this model
        )
        # Should produce valid context for 47B MoE on 2x80GB
        assert max_ctx >= 100_000


class TestRequiredUtilization:
    def test_reasonable_context(self, qwen3_8b: ModelConfig):
        """Test utilization calculation for reasonable context."""
        util = calculate_required_utilization(
            gpu_memory_gib=80,
            model=qwen3_8b,
            target_context=8192,
            gpu_count=1,
        )
        assert 0.1 <= util <= 0.95
        # 8K context on 80GB should be easily achievable
        assert util <= 0.5

    def test_high_context_needs_more_utilization(self, qwen3_8b: ModelConfig):
        """Test that higher context requires more utilization."""
        util_low = calculate_required_utilization(
            gpu_memory_gib=80,
            model=qwen3_8b,
            target_context=8192,
            gpu_count=1,
        )
        util_high = calculate_required_utilization(
            gpu_memory_gib=80,
            model=qwen3_8b,
            target_context=128000,
            gpu_count=1,
        )
        # Higher context should require more utilization
        assert util_high > util_low

    def test_utilization_rounds_up(self, qwen3_8b: ModelConfig):
        """Test that utilization rounds up to nearest 0.05."""
        util = calculate_required_utilization(
            gpu_memory_gib=80,
            model=qwen3_8b,
            target_context=4096,
            gpu_count=1,
        )
        # Should be rounded to nearest 0.05
        assert (util * 20) % 1 == pytest.approx(0, abs=0.001)


class TestMemoryRequirements:
    def test_qwen3_8b(self, qwen3_8b: ModelConfig):
        """Test memory requirements for Qwen3-8B."""
        min_mem, rec_mem = get_memory_requirements(qwen3_8b)

        # 8B model with 2 bytes/param = 16 GiB weights
        # Min = weights * 1.2 = 19 GiB
        assert 18 <= min_mem <= 25
        # Rec = weights * 1.3 + kv_for_4k = 16*1.3 + 0.56 ≈ 21 GiB
        assert 19 <= rec_mem <= 30
        # Rec should be higher than min
        assert rec_mem > min_mem

    def test_mixtral_8x7b(self, mixtral_8x7b: ModelConfig):
        """Test memory requirements for MoE model."""
        min_mem, rec_mem = get_memory_requirements(mixtral_8x7b)

        # ~47B params at 2 bytes = ~94 GiB weights
        assert min_mem >= 100
        assert rec_mem > min_mem
