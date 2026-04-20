"""Tests for output formatters."""

import pytest

from kv_atlas.core.models import (
    AnalysisResult,
    GPUConfig,
    GPUSuggestion,
    ModelConfig,
    SimilarModel,
)
from kv_atlas.core.nim_catalog import NIMModel
from kv_atlas.formatters.slack_blocks import (
    format_analysis_blocks,
    format_error_blocks,
    format_help_blocks,
    format_nim_blocks,
)


@pytest.fixture
def sample_model() -> ModelConfig:
    """Sample model config for testing."""
    return ModelConfig(
        model_id="Qwen/Qwen3-8B",
        num_layers=36,
        num_kv_heads=8,
        head_dim=128,
        num_params_b=8.0,
        bits_per_param=16,
        architecture="Qwen2ForCausalLM",
        max_seq_len=32768,
    )


@pytest.fixture
def sample_gpu_suggestions() -> list[GPUSuggestion]:
    """Sample GPU suggestions."""
    return [
        GPUSuggestion(gpu_type="h100", memory_gib=80, status="recommended", max_context=32000),
        GPUSuggestion(gpu_type="a100-80gb", memory_gib=80, status="recommended", max_context=32000),
        GPUSuggestion(gpu_type="l40s", memory_gib=48, status="recommended", max_context=16000),
        GPUSuggestion(gpu_type="t4", memory_gib=16, status="insufficient", max_context=None),
    ]


@pytest.fixture
def sample_analysis_result(sample_model, sample_gpu_suggestions) -> AnalysisResult:
    """Sample analysis result."""
    return AnalysisResult(
        model=sample_model,
        gpu=GPUConfig(gpu_type="h100", memory_gib=80, gpu_count=1),
        max_context=32000,
        utilization=0.9,
        gpu_suggestions=sample_gpu_suggestions,
    )


class TestFormatAnalysisBlocks:
    def test_returns_list_of_blocks(self, sample_analysis_result):
        """Test that format_analysis_blocks returns a list of blocks."""
        blocks = format_analysis_blocks(sample_analysis_result)

        assert isinstance(blocks, list)
        assert len(blocks) > 0

    def test_has_header_block(self, sample_analysis_result):
        """Test that result has a header block with model name."""
        blocks = format_analysis_blocks(sample_analysis_result)

        headers = [b for b in blocks if b.get("type") == "header"]
        assert len(headers) >= 1
        assert "Qwen/Qwen3-8B" in headers[0]["text"]["text"]

    def test_has_section_blocks(self, sample_analysis_result):
        """Test that result has section blocks."""
        blocks = format_analysis_blocks(sample_analysis_result)

        sections = [b for b in blocks if b.get("type") == "section"]
        assert len(sections) > 0

    def test_has_gpu_info_when_gpu_provided(self, sample_analysis_result):
        """Test that GPU info is included when GPU config is provided."""
        blocks = format_analysis_blocks(sample_analysis_result)

        block_text = str(blocks)
        assert "H100" in block_text or "h100" in block_text.lower()
        assert "80" in block_text  # Memory

    def test_has_vllm_command(self, sample_analysis_result):
        """Test that vLLM command is included."""
        blocks = format_analysis_blocks(sample_analysis_result)

        # Find rich_text_preformatted block (code block)
        has_code = any(
            b.get("type") == "rich_text"
            for b in blocks
        )
        assert has_code

    def test_without_gpu_shows_hint(self, sample_model, sample_gpu_suggestions):
        """Test that result without GPU shows usage hint."""
        result = AnalysisResult(
            model=sample_model,
            gpu=None,
            gpu_suggestions=sample_gpu_suggestions,
        )
        blocks = format_analysis_blocks(result)

        # Should have context block with hint
        contexts = [b for b in blocks if b.get("type") == "context"]
        assert len(contexts) > 0

    def test_includes_nim_suggestion(self, sample_analysis_result):
        """Test that NIM suggestion is included when provided."""
        nim = NIMModel(
            nim_id="meta/llama-3.1-8b-instruct",
            name="Llama 3.1 8B",
            organization="Meta",
            params_b=8.0,
            tool_calling=True,
        )
        blocks = format_analysis_blocks(sample_analysis_result, nim_suggestion=nim)

        block_text = str(blocks)
        assert "NIM" in block_text or "nim" in block_text.lower()


class TestFormatErrorBlocks:
    def test_returns_list_of_blocks(self):
        """Test that format_error_blocks returns a list."""
        blocks = format_error_blocks("Test error")

        assert isinstance(blocks, list)
        assert len(blocks) > 0

    def test_includes_error_message(self):
        """Test that error message is included."""
        blocks = format_error_blocks("Model not found: test/model")

        block_text = str(blocks)
        assert "Model not found" in block_text

    def test_includes_model_id_when_provided(self):
        """Test that model ID is included when provided."""
        blocks = format_error_blocks("Error", model_id="test/model")

        block_text = str(blocks)
        assert "test/model" in block_text


class TestFormatHelpBlocks:
    def test_returns_list_of_blocks(self):
        """Test that format_help_blocks returns a list."""
        blocks = format_help_blocks()

        assert isinstance(blocks, list)
        assert len(blocks) > 0

    def test_has_header(self):
        """Test that help has a header."""
        blocks = format_help_blocks()

        headers = [b for b in blocks if b.get("type") == "header"]
        assert len(headers) >= 1

    def test_includes_commands(self):
        """Test that help includes command examples."""
        blocks = format_help_blocks()

        block_text = str(blocks)
        assert "/kv-atlas" in block_text

    def test_includes_gpu_list(self):
        """Test that help includes GPU list."""
        blocks = format_help_blocks()

        block_text = str(blocks)
        assert "h100" in block_text


class TestFormatNIMBlocks:
    def test_returns_list_of_blocks(self, sample_model):
        """Test that format_nim_blocks returns a list."""
        nim = NIMModel(
            nim_id="meta/llama-3.1-8b-instruct",
            name="Llama 3.1 8B",
            organization="Meta",
            params_b=8.0,
        )
        docker_cmd = "docker run --gpus all nvcr.io/nim/meta/llama-3.1-8b-instruct"

        blocks = format_nim_blocks(nim, docker_cmd, "h100", 1, sample_model)

        assert isinstance(blocks, list)
        assert len(blocks) > 0

    def test_includes_docker_command(self, sample_model):
        """Test that docker command is included."""
        nim = NIMModel(
            nim_id="meta/llama-3.1-8b-instruct",
            name="Llama 3.1 8B",
            organization="Meta",
            params_b=8.0,
        )
        docker_cmd = "docker run --gpus all nvcr.io/nim/meta/llama-3.1-8b-instruct"

        blocks = format_nim_blocks(nim, docker_cmd, "h100", 1, sample_model)

        block_text = str(blocks)
        assert "docker" in block_text.lower()

    def test_includes_container_info(self, sample_model):
        """Test that container info is included."""
        nim = NIMModel(
            nim_id="meta/llama-3.1-8b-instruct",
            name="Llama 3.1 8B",
            organization="Meta",
            params_b=8.0,
        )
        docker_cmd = "docker run --gpus all nvcr.io/nim/meta/llama-3.1-8b-instruct"

        blocks = format_nim_blocks(nim, docker_cmd, None, 1, sample_model)

        block_text = str(blocks)
        assert "nvcr.io" in block_text

    def test_shows_features(self, sample_model):
        """Test that NIM features are shown."""
        nim = NIMModel(
            nim_id="meta/llama-3.1-8b-instruct",
            name="Llama 3.1 8B",
            organization="Meta",
            params_b=8.0,
            tool_calling=True,
            lora_support=True,
        )
        docker_cmd = "docker run --gpus all nvcr.io/nim/meta/llama-3.1-8b-instruct"

        blocks = format_nim_blocks(nim, docker_cmd, None, 1, sample_model)

        block_text = str(blocks)
        assert "Tool calling" in block_text or "tool" in block_text.lower()


class TestSlackBlockStructure:
    """Test that Slack blocks have valid structure."""

    def test_all_blocks_have_type(self, sample_analysis_result):
        """Test that all blocks have a type field."""
        blocks = format_analysis_blocks(sample_analysis_result)

        for block in blocks:
            assert "type" in block

    def test_section_blocks_have_text(self, sample_analysis_result):
        """Test that section blocks have text field."""
        blocks = format_analysis_blocks(sample_analysis_result)

        sections = [b for b in blocks if b.get("type") == "section"]
        for section in sections:
            assert "text" in section
            assert "type" in section["text"]

    def test_header_blocks_have_text(self, sample_analysis_result):
        """Test that header blocks have text field."""
        blocks = format_analysis_blocks(sample_analysis_result)

        headers = [b for b in blocks if b.get("type") == "header"]
        for header in headers:
            assert "text" in header
            assert header["text"]["type"] == "plain_text"
