"""Tests for NIM catalog."""

import pytest

from kv_atlas.core.nim_catalog import (
    find_nim_for_model,
    get_nim_by_id,
    get_all_nims,
    generate_nim_docker_command,
    get_similar_nims,
    NIMModel,
    NIMCertifiedProfile,
)


class TestFindNIMForModel:
    def test_find_llama_8b(self):
        """Test finding NIM for Llama 3.1 8B."""
        nim = find_nim_for_model("meta-llama/Llama-3.1-8B-Instruct")
        assert nim is not None
        assert nim.nim_id == "meta/llama-3.1-8b-instruct"
        assert nim.params_b == 8.0

    def test_find_llama_70b(self):
        """Test finding NIM for Llama 3.1 70B."""
        nim = find_nim_for_model("meta-llama/Llama-3.1-70B-Instruct")
        assert nim is not None
        assert nim.nim_id == "meta/llama-3.1-70b-instruct"
        assert nim.min_gpus == 2

    def test_find_mistral_7b(self):
        """Test finding NIM for Mistral 7B."""
        nim = find_nim_for_model("mistralai/Mistral-7B-Instruct-v0.3")
        assert nim is not None
        assert "mistral" in nim.nim_id.lower()

    def test_no_match_returns_none(self):
        """Test non-matching model returns None."""
        nim = find_nim_for_model("unknown/CustomModel-8B")
        assert nim is None

    def test_case_insensitive(self):
        """Test case-insensitive matching."""
        nim1 = find_nim_for_model("META-LLAMA/LLAMA-3.1-8B-INSTRUCT")
        nim2 = find_nim_for_model("meta-llama/llama-3.1-8b-instruct")
        assert nim1 is not None
        assert nim2 is not None
        assert nim1.nim_id == nim2.nim_id


class TestGetNIMById:
    def test_get_by_id(self):
        """Test getting NIM by ID."""
        nim = get_nim_by_id("meta/llama-3.1-8b-instruct")
        assert nim is not None
        assert nim.nim_id == "meta/llama-3.1-8b-instruct"

    def test_get_by_id_case_insensitive(self):
        """Test case-insensitive ID lookup."""
        nim = get_nim_by_id("META/LLAMA-3.1-8B-INSTRUCT")
        assert nim is not None

    def test_nonexistent_id(self):
        """Test nonexistent ID returns None."""
        nim = get_nim_by_id("nonexistent/model")
        assert nim is None


class TestGetAllNIMs:
    def test_returns_list(self):
        """Test get_all_nims returns a list."""
        nims = get_all_nims()
        assert isinstance(nims, list)
        assert len(nims) > 0

    def test_sorted_by_params(self):
        """Test NIMs are sorted by parameter count."""
        nims = get_all_nims()
        params = [n.params_b for n in nims]
        assert params == sorted(params)

    def test_no_duplicates(self):
        """Test no duplicate nim_ids."""
        nims = get_all_nims()
        ids = [n.nim_id for n in nims]
        assert len(ids) == len(set(ids))


class TestGenerateNIMDockerCommand:
    def test_single_gpu_command(self):
        """Test docker command for single GPU."""
        nim = NIMModel(
            nim_id="meta/llama-3.1-8b-instruct",
            name="Llama 3.1 8B",
            organization="Meta",
            params_b=8.0,
        )
        cmd = generate_nim_docker_command(nim, gpu_count=1)

        assert "docker run" in cmd
        assert "--gpus all" in cmd
        assert "nvcr.io/nim/meta/llama-3.1-8b-instruct" in cmd
        assert "NGC_API_KEY" in cmd

    def test_multi_gpu_command(self):
        """Test docker command for multiple GPUs."""
        nim = NIMModel(
            nim_id="meta/llama-3.1-70b-instruct",
            name="Llama 3.1 70B",
            organization="Meta",
            params_b=70.0,
            min_gpus=2,
        )
        cmd = generate_nim_docker_command(nim, gpu_count=4)

        assert "docker run" in cmd
        assert '"device=0,1,2,3"' in cmd
        assert "nvcr.io/nim/meta/llama-3.1-70b-instruct" in cmd

    def test_custom_port(self):
        """Test custom port in docker command."""
        nim = NIMModel(
            nim_id="meta/llama-3.1-8b-instruct",
            name="Llama 3.1 8B",
            organization="Meta",
            params_b=8.0,
        )
        cmd = generate_nim_docker_command(nim, gpu_count=1, port=9000)

        assert "-p 9000:8000" in cmd


class TestGetSimilarNIMs:
    def test_same_family(self):
        """Test getting similar NIMs in same family."""
        nim = get_nim_by_id("meta/llama-3.1-8b-instruct")
        assert nim is not None

        similar = get_similar_nims(nim)

        # Should return NIMs in same family
        assert len(similar) > 0
        # Should not include the original
        assert all(s.nim_id != nim.nim_id for s in similar)
        # Should all be Llama family
        assert all("llama" in s.nim_id.lower() for s in similar)

    def test_sorted_by_size_proximity(self):
        """Test similar NIMs sorted by size proximity."""
        nim = get_nim_by_id("meta/llama-3.1-8b-instruct")
        assert nim is not None

        similar = get_similar_nims(nim)

        # The closest size should come first
        if len(similar) >= 2:
            diffs = [abs(s.params_b - nim.params_b) for s in similar]
            assert diffs == sorted(diffs)

    def test_limit_respected(self):
        """Test limit parameter is respected."""
        nim = get_nim_by_id("meta/llama-3.1-8b-instruct")
        assert nim is not None

        similar = get_similar_nims(nim, limit=2)
        assert len(similar) <= 2


class TestNIMModelPydantic:
    def test_nim_model_creation(self):
        """Test NIMModel creation with Pydantic."""
        nim = NIMModel(
            nim_id="test/model",
            name="Test Model",
            organization="Test",
            params_b=8.0,
            tool_calling=True,
            certified_profiles=[
                NIMCertifiedProfile(
                    gpu_type="h100",
                    precision="FP8",
                    profile="Throughput",
                    gpu_count=1,
                )
            ],
        )

        assert nim.nim_id == "test/model"
        assert nim.tool_calling is True
        assert len(nim.certified_profiles) == 1
        assert nim.certified_profiles[0].gpu_type == "h100"

    def test_nim_model_defaults(self):
        """Test NIMModel default values."""
        nim = NIMModel(
            nim_id="test/model",
            name="Test Model",
            organization="Test",
            params_b=8.0,
        )

        assert nim.hf_model_id is None
        assert nim.tool_calling is False
        assert nim.lora_support is False
        assert nim.min_gpus == 1
        assert nim.recommended_gpus is None
        assert nim.certified_profiles == []

    def test_nim_certified_profile_creation(self):
        """Test NIMCertifiedProfile creation."""
        profile = NIMCertifiedProfile(
            gpu_type="h100",
            precision="FP8",
            profile="Latency",
            gpu_count=2,
        )

        assert profile.gpu_type == "h100"
        assert profile.precision == "FP8"
        assert profile.profile == "Latency"
        assert profile.gpu_count == 2
