"""Tests for HuggingFace API client."""

import pytest
import httpx
import respx

from kv_atlas.clients.huggingface import HuggingFaceClient, fetch_similar_models
from kv_atlas.core.models import ModelConfig


@pytest.fixture
def sample_config_json():
    """Sample config.json response for Qwen3-8B."""
    return {
        "architectures": ["Qwen2ForCausalLM"],
        "hidden_size": 4096,
        "intermediate_size": 11008,
        "num_hidden_layers": 36,
        "num_attention_heads": 32,
        "num_key_value_heads": 8,
        "head_dim": 128,
        "vocab_size": 152064,
        "max_position_embeddings": 32768,
        "torch_dtype": "bfloat16",
    }


@pytest.fixture
def sample_model_info():
    """Sample model info API response."""
    return {
        "id": "Qwen/Qwen3-8B",
        "safetensors": {"total": 8_000_000_000},
        "createdAt": "2025-04-29T08:00:00.000Z",
    }


class TestFetchModelConfig:
    @respx.mock
    @pytest.mark.asyncio
    async def test_fetch_model_config_success(self, sample_config_json, sample_model_info):
        """Test successful model config fetch."""
        respx.get("https://huggingface.co/Qwen/Qwen3-8B/raw/main/config.json").mock(
            return_value=httpx.Response(200, json=sample_config_json)
        )
        respx.get("https://huggingface.co/api/models/Qwen/Qwen3-8B").mock(
            return_value=httpx.Response(200, json=sample_model_info)
        )

        async with httpx.AsyncClient() as client:
            hf_client = HuggingFaceClient(client)
            config = await hf_client.fetch_model_config("Qwen/Qwen3-8B")

        assert config.model_id == "Qwen/Qwen3-8B"
        assert config.num_layers == 36
        assert config.num_kv_heads == 8
        assert config.head_dim == 128
        assert config.architecture == "Qwen2ForCausalLM"
        assert config.max_seq_len == 32768

    @respx.mock
    @pytest.mark.asyncio
    async def test_fetch_model_config_404(self):
        """Test 404 error handling."""
        respx.get("https://huggingface.co/nonexistent/model/raw/main/config.json").mock(
            return_value=httpx.Response(404)
        )

        async with httpx.AsyncClient() as client:
            hf_client = HuggingFaceClient(client)
            with pytest.raises(httpx.HTTPStatusError) as exc_info:
                await hf_client.fetch_model_config("nonexistent/model")
            assert exc_info.value.response.status_code == 404

    @respx.mock
    @pytest.mark.asyncio
    async def test_fetch_model_config_401(self):
        """Test unauthorized error handling."""
        respx.get("https://huggingface.co/gated/model/raw/main/config.json").mock(
            return_value=httpx.Response(401, json={"error": "Unauthorized"})
        )

        async with httpx.AsyncClient() as client:
            hf_client = HuggingFaceClient(client)
            with pytest.raises(httpx.HTTPStatusError) as exc_info:
                await hf_client.fetch_model_config("gated/model")
            assert exc_info.value.response.status_code == 401

    @respx.mock
    @pytest.mark.asyncio
    async def test_fetch_model_config_403(self):
        """Test forbidden (gated model) error handling."""
        respx.get("https://huggingface.co/gated/model/raw/main/config.json").mock(
            return_value=httpx.Response(403, json={"error": "Access denied"})
        )

        async with httpx.AsyncClient() as client:
            hf_client = HuggingFaceClient(client)
            with pytest.raises(httpx.HTTPStatusError) as exc_info:
                await hf_client.fetch_model_config("gated/model")
            assert exc_info.value.response.status_code == 403


class TestQuantizationDetection:
    @respx.mock
    @pytest.mark.asyncio
    async def test_detect_fp8_quantization(self, sample_model_info):
        """Test FP8 quantization detection."""
        config_with_fp8 = {
            "architectures": ["Qwen2ForCausalLM"],
            "hidden_size": 4096,
            "num_hidden_layers": 36,
            "num_attention_heads": 32,
            "num_key_value_heads": 8,
            "torch_dtype": "float8_e4m3fn",
        }
        respx.get("https://huggingface.co/Qwen/Qwen3-8B-FP8/raw/main/config.json").mock(
            return_value=httpx.Response(200, json=config_with_fp8)
        )
        respx.get("https://huggingface.co/api/models/Qwen/Qwen3-8B-FP8").mock(
            return_value=httpx.Response(200, json=sample_model_info)
        )

        async with httpx.AsyncClient() as client:
            hf_client = HuggingFaceClient(client)
            config = await hf_client.fetch_model_config("Qwen/Qwen3-8B-FP8")

        assert config.bits_per_param == 8


class TestFetchSimilarModels:
    @respx.mock
    @pytest.mark.asyncio
    async def test_fetch_similar_models(self):
        """Test fetching similar model suggestions."""
        model = ModelConfig(
            model_id="Qwen/Qwen3-8B",
            num_layers=36,
            num_kv_heads=8,
            head_dim=128,
            num_params_b=8.0,
        )

        # Mock quantized versions search
        respx.get("https://huggingface.co/api/models").mock(
            return_value=httpx.Response(200, json=[
                {"id": "Qwen/Qwen3-8B-AWQ"},
                {"id": "Qwen/Qwen3-8B-GPTQ"},
            ])
        )

        async with httpx.AsyncClient() as client:
            hf_client = HuggingFaceClient(client)
            result = await fetch_similar_models(hf_client, model)

        assert "quantized" in result
        assert "same_family" in result
        assert "similar_size" in result
