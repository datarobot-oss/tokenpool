"""GPU detection utilities."""

import subprocess

NVIDIA_SMI_PATH = "/usr/bin/nvidia-smi"


def detect_gpu_type() -> str | None:
    """Auto-detect the GPU type from nvidia-smi.

    Returns:
        GPU type string (e.g., "h100", "a100-80gb") or None if detection fails.
    """
    try:
        # First try to get name and memory
        result = subprocess.run(
            [NVIDIA_SMI_PATH, "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"],
            capture_output=True,
            text=True,
            timeout=10,
        )
        if result.returncode != 0:
            return None

        # Parse first GPU (assume homogeneous setup)
        line = result.stdout.strip().split("\n")[0]
        if not line:
            return None

        parts = line.split(",")
        gpu_name = parts[0].strip().lower()

        # Try to parse memory, but handle [N/A] or missing values
        memory_gib = None
        if len(parts) >= 2:
            mem_str = parts[1].strip()
            if mem_str and mem_str != "[N/A]":
                try:
                    memory_mib = int(mem_str)
                    memory_gib = memory_mib // 1024
                except ValueError:
                    pass

        # Map GPU name to our catalog names
        return _map_gpu_name(gpu_name, memory_gib)

    except (subprocess.TimeoutExpired, FileNotFoundError, ValueError):
        return None


def _map_gpu_name(gpu_name: str, memory_gib: int | None) -> str | None:
    """Map nvidia-smi GPU name to our catalog name."""
    gpu_name = gpu_name.lower()

    # H100
    if "h100" in gpu_name:
        return "h100"

    # H200
    if "h200" in gpu_name:
        return "h200"

    # A100
    if "a100" in gpu_name:
        if memory_gib is not None and memory_gib >= 70:
            return "a100-80gb"
        else:
            return "a100-40gb"

    # L40S / L40
    if "l40s" in gpu_name:
        return "l40s"
    if "l40" in gpu_name:
        return "l40"

    # A10
    if "a10g" in gpu_name:
        return "a10g"
    if "a10" in gpu_name:
        return "a10"

    # V100
    if "v100" in gpu_name:
        if memory_gib is not None and memory_gib >= 28:
            return "v100"
        else:
            return "v100-16gb"

    # T4
    if "t4" in gpu_name:
        return "t4"

    # RTX 4090
    if "4090" in gpu_name:
        return "rtx-4090"

    # RTX 3090
    if "3090" in gpu_name:
        return "rtx-3090"

    # GB200 / GB10
    if "gb200" in gpu_name:
        return "gb200"
    if "gb10" in gpu_name or "grace" in gpu_name:
        return "nvidia-gb10"

    return None


def get_gpu_count() -> int:
    """Get the number of available GPUs.

    Returns:
        Number of GPUs, or 0 if detection fails.
    """
    try:
        result = subprocess.run(
            [NVIDIA_SMI_PATH, "--query-gpu=name", "--format=csv,noheader"],
            capture_output=True,
            text=True,
            timeout=10,
        )
        if result.returncode != 0:
            return 0

        # Count lines (each GPU returns a line)
        lines = [line for line in result.stdout.strip().split("\n") if line.strip()]
        return len(lines)

    except (subprocess.TimeoutExpired, FileNotFoundError):
        return 0


def get_gpu_info() -> dict | None:
    """Get detailed GPU information.

    Returns:
        Dict with gpu_type, gpu_count, memory_gib, or None if detection fails.
    """
    gpu_type = detect_gpu_type()
    if not gpu_type:
        return None

    gpu_count = get_gpu_count()
    if gpu_count == 0:
        return None

    from ..core.gpu_catalog import get_gpu_memory

    memory_gib = get_gpu_memory(gpu_type)

    return {
        "gpu_type": gpu_type,
        "gpu_count": gpu_count,
        "memory_gib": memory_gib,
    }
