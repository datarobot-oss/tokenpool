"""GPU memory catalog."""

GPU_CATALOG: dict[str, int] = {
    # NVIDIA A100
    "a100-40gb": 40,
    "a100-80gb": 80,
    "a100": 40,
    # NVIDIA H100
    "h100": 80,
    "h100-80gb": 80,
    "h100-sxm": 80,
    # NVIDIA B200
    "b200": 192,
    # NVIDIA H200
    "h200": 141,
    # NVIDIA GH200 (multiple variants)
    "gh200-480gb": 480,
    "gh200-144gb": 144,
    "gh200": 144,  # Default to 144GB variant
    # NVIDIA L40/L40S
    "l40s": 48,
    "l40": 48,
    # NVIDIA A10
    "a10": 24,
    "a10g": 24,
    # NVIDIA T4
    "t4": 16,
    # NVIDIA V100
    "v100": 32,
    "v100-32gb": 32,
    "v100-16gb": 16,
    # NVIDIA Grace Blackwell
    "gb10": 128,
    "nvidia-gb10": 128,
    "gb200": 192,
    # Consumer GPUs
    "rtx-5090": 32,
    "rtx-4090": 24,
    "rtx-3090": 24,
}

# Preferred GPU names for each memory tier (for deduplication display)
PREFERRED_GPUS: dict[int, str] = {
    16: "t4",
    24: "a10",
    32: "v100",
    40: "a100-40gb",
    48: "l40s",
    80: "h100",  # Prefer H100 over A100-80GB for 80GB tier
    128: "gb10",
    141: "h200",
    144: "gh200-144gb",
    192: "b200",  # Prefer B200 over GB200 for 192GB tier
    480: "gh200-480gb",
}

# Common multi-GPU configurations to suggest
MULTI_GPU_CONFIGS = [
    ("a100-80gb", [2, 4, 8]),
    ("h100", [2, 4, 8]),
    ("a100-40gb", [2, 4, 8]),
    ("l40s", [2, 4, 8]),
]


def get_gpu_memory(gpu_type: str) -> int | None:
    """Get GPU memory in GiB for a given GPU type."""
    return GPU_CATALOG.get(gpu_type.lower())


def get_all_gpus_sorted() -> list[tuple[str, int]]:
    """Get all GPUs sorted by memory (ascending), deduplicated by memory size.

    Uses PREFERRED_GPUS to pick the best name for each memory tier.
    """
    # Get unique memory tiers
    memory_tiers = sorted(set(GPU_CATALOG.values()))
    result = []
    for mem in memory_tiers:
        # Use preferred GPU name if available, otherwise pick first matching
        if mem in PREFERRED_GPUS:
            gpu_name = PREFERRED_GPUS[mem]
        else:
            gpu_name = next(gpu for gpu, m in GPU_CATALOG.items() if m == mem)
        result.append((gpu_name, mem))
    return result
