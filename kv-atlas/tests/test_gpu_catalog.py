"""Tests for GPU catalog."""


from kv_atlas.core.gpu_catalog import (
    GPU_CATALOG,
    get_all_gpus_sorted,
    get_gpu_memory,
)


class TestGetGPUMemory:
    def test_known_gpus(self):
        """Test memory lookup for known GPU types."""
        assert get_gpu_memory("h100") == 80
        assert get_gpu_memory("a100-80gb") == 80
        assert get_gpu_memory("a100-40gb") == 40
        assert get_gpu_memory("l40s") == 48
        assert get_gpu_memory("t4") == 16

    def test_case_insensitive(self):
        """Test that lookup is case-insensitive."""
        assert get_gpu_memory("H100") == 80
        assert get_gpu_memory("A100-80GB") == 80
        assert get_gpu_memory("L40S") == 48

    def test_unknown_gpu(self):
        """Test that unknown GPU returns None."""
        assert get_gpu_memory("unknown-gpu") is None
        assert get_gpu_memory("") is None


class TestGetAllGPUsSorted:
    def test_sorted_by_memory(self):
        """Test that GPUs are sorted by memory ascending."""
        gpus = get_all_gpus_sorted()
        memories = [mem for _, mem in gpus]
        assert memories == sorted(memories)

    def test_no_duplicate_memory(self):
        """Test that there are no duplicate memory sizes (deduplicated)."""
        gpus = get_all_gpus_sorted()
        memories = [mem for _, mem in gpus]
        assert len(memories) == len(set(memories))

    def test_common_gpus_present(self):
        """Test that common GPUs are in the list."""
        gpus = get_all_gpus_sorted()

        # At least one GPU per common memory tier should be present
        memories = [mem for _, mem in gpus]
        assert 16 in memories  # T4
        assert 24 in memories  # A10/RTX-4090
        assert 48 in memories  # L40S
        assert 80 in memories  # H100/A100-80GB


class TestGPUCatalog:
    def test_catalog_not_empty(self):
        """Test that catalog has entries."""
        assert len(GPU_CATALOG) > 10

    def test_all_values_positive(self):
        """Test that all memory values are positive."""
        for gpu, mem in GPU_CATALOG.items():
            assert mem > 0, f"{gpu} has invalid memory: {mem}"

    def test_aliases_consistent(self):
        """Test that GPU aliases have consistent values."""
        # H100 variants
        assert GPU_CATALOG.get("h100") == GPU_CATALOG.get("h100-80gb")
        assert GPU_CATALOG.get("h100") == GPU_CATALOG.get("h100-sxm")

        # A100 base is 40GB
        assert GPU_CATALOG.get("a100") == GPU_CATALOG.get("a100-40gb")

        # GB10 variants
        assert GPU_CATALOG.get("gb10") == GPU_CATALOG.get("nvidia-gb10")
