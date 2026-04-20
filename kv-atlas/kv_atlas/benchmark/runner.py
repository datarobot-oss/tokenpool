"""Benchmark runner - starts vLLM server and runs benchmarks using aiperf."""

import asyncio
import json
import os
import re
import signal
import subprocess
import time
from pathlib import Path

import httpx

from .results import BenchmarkResult, BenchmarkSummary

# kv-atlas project root (where pyproject.toml lives)
KV_ATLAS_DIR = Path(__file__).parent.parent.parent

# Approximate GiB per vLLM GPU block for KV cache estimation.
# vLLM allocates KV cache in fixed-size blocks. This factor converts
# block count to GiB. The actual value varies by model architecture
# (head_dim, num_kv_heads, num_layers) but 0.002 is a conservative
# estimate for typical 7B-70B models with BF16 KV cache.
GIB_PER_GPU_BLOCK = 0.002

# Environment variables for Python-based vLLM (uv run vllm serve)
VLLM_ENV_PYTHON = {
    "VLLM_ATTENTION_BACKEND": "TORCH_SDPA_VLLM_V1",
    "VLLM_USE_V1": "1",
    "VLLM_DISABLE_COMPILE_CACHE": "1",
    "TORCH_COMPILE_DISABLE": "1",
}

# Environment variables for container-based vLLM (NVIDIA container)
VLLM_ENV_CONTAINER = {
    "VLLM_ATTENTION_BACKEND": "FLASHINFER",
}

# Default container image
DEFAULT_VLLM_CONTAINER = "nvcr.io/nvidia/vllm:25.12.post1-py3"


class BenchmarkRunner:
    """Runs vLLM benchmarks with different configurations using aiperf.
    
    Supports two modes:
    1. Local mode: Starts its own vLLM server with configurable parameters
    2. External mode: Benchmarks an existing vLLM server (set external_url)
    """

    ISL_OSL_COMBINATIONS = [
        (256, 128),
        (512, 128),
        (512, 256),
        (1024, 256),
        (1024, 512),
        (2048, 512),
    ]

    # Parameter search space for max_num_seqs and max_num_batched_tokens
    # Lower values = latency-optimized (fast TTFT, responsive to load changes)
    # Higher values = throughput-optimized (better GPU utilization, higher latency)
    NUM_SEQS_OPTIONS = [1, 2, 4, 8, 16, 32]
    NUM_BATCHED_TOKENS_OPTIONS = [256, 512, 1024, 2048, 4096]

    def __init__(
        self,
        model_id: str,
        gpu_type: str,
        gpu_count: int,
        max_model_len: int,
        utilization: float = 0.9,
        port: int = 8004,
        max_latency_ms: int = 500,
        num_prompts: int = 200,
        output_dir: Path | None = None,
        skip_param_search: bool = False,
        default_max_num_seqs: int = 4,
        default_max_num_batched_tokens: int = 512,
        external_url: str | None = None,
        use_container: bool = False,
        container_image: str | None = None,
        kv_cache_gib: float | None = None,
    ):
        self.model_id = model_id
        self.gpu_type = gpu_type
        self.gpu_count = gpu_count
        self.max_model_len = max_model_len
        self.utilization = utilization
        self.port = port
        self.max_latency_ms = max_latency_ms
        self.num_prompts = num_prompts
        self.output_dir = output_dir or Path(f"./results/{int(time.time())}")
        self.output_dir.mkdir(parents=True, exist_ok=True)
        self.skip_param_search = skip_param_search
        self.default_max_num_seqs = default_max_num_seqs
        self.default_max_num_batched_tokens = default_max_num_batched_tokens
        self.external_url = external_url
        self.use_container = use_container
        self.container_image = container_image or DEFAULT_VLLM_CONTAINER
        self._precomputed_kv_cache_gib = kv_cache_gib

        self._server_process: subprocess.Popen | None = None
        self._container_id: str | None = None
        self._hostname = os.environ.get("HOSTNAME", "localhost")
        
        # In external mode, derive the server URL from external_url
        if self.external_url:
            self._server_url = self.external_url.rstrip("/")
        else:
            self._server_url = f"http://{self._hostname}:{self.port}"

    def _is_server_running(self) -> bool:
        if self.use_container:
            return self._container_id is not None
        return self._server_process is not None and self._server_process.poll() is None

    async def _check_external_server(self) -> bool:
        """Check if the external server is reachable."""
        async with httpx.AsyncClient(timeout=10.0) as client:
            try:
                resp = await client.get(f"{self._server_url}/health")
                if resp.status_code == 200:
                    print("  Server is healthy")
                    return True
                print(f"  Server returned status {resp.status_code}")
                return False
            except httpx.RequestError as e:
                print(f"  Cannot reach server: {e}")
                return False

    async def _query_server_config(self) -> dict:
        """Query external server for its configuration."""
        config = {}
        async with httpx.AsyncClient(timeout=10.0) as client:
            # Try /metrics endpoint first (vLLM exposes config there)
            try:
                resp = await client.get(f"{self._server_url}/metrics")
                if resp.status_code == 200:
                    metrics_text = resp.text
                    # Parse max_num_seqs from vLLM metrics
                    # vLLM exposes: vllm:num_requests_running, vllm:num_requests_waiting
                    # and config info in various metrics
                    import re
                    # Look for max_num_seqs in metrics comments or labels
                    match = re.search(r'max_num_seqs["\s:=]+(\d+)', metrics_text)
                    if match:
                        config["max_num_seqs"] = int(match.group(1))
            except httpx.RequestError:
                pass

            # Try /v1/models endpoint
            try:
                resp = await client.get(f"{self._server_url}/v1/models")
                if resp.status_code == 200:
                    data = resp.json()
                    if data.get("data"):
                        model_info = data["data"][0]
                        # vLLM may expose max_model_len here
                        if "max_model_len" in model_info:
                            config["max_model_len"] = model_info["max_model_len"]
            except (httpx.RequestError, json.JSONDecodeError, KeyError, IndexError):
                pass

        return config

    async def _extract_kv_cache_from_metrics(self) -> float | None:
        """Extract KV cache size from external server's /metrics endpoint."""
        async with httpx.AsyncClient(timeout=10.0) as client:
            try:
                resp = await client.get(f"{self._server_url}/metrics")
                if resp.status_code != 200:
                    return None
                
                metrics_text = resp.text
                
                # vLLM exposes gpu_cache_usage_perc and num_gpu_blocks metrics
                # Parse gpu_blocks to estimate KV cache size
                patterns = [
                    r'vllm:gpu_cache_usage_perc\{[^}]*\}\s+([\d.]+)',
                    r'vllm:num_gpu_blocks\{[^}]*\}\s+(\d+)',
                    r'gpu_kv_cache_usage\{[^}]*\}\s+([\d.]+)',
                ]
                
                for pattern in patterns:
                    match = re.search(pattern, metrics_text)
                    if match:
                        value = float(match.group(1))
                        if "blocks" in pattern.lower():
                            return value * GIB_PER_GPU_BLOCK
                        # If it's a percentage, we can't derive absolute GiB
                        # without knowing total GPU memory
                
                # Alternative: look for total KV cache blocks allocated
                block_match = re.search(r'gpu_blocks["\s:]+(\d+)', metrics_text)
                if block_match:
                    return float(block_match.group(1)) * GIB_PER_GPU_BLOCK
                    
            except httpx.RequestError:
                pass
        
        return None

    async def run(self) -> BenchmarkSummary:
        """Run the complete benchmark suite."""
        try:
            if self.external_url:
                # External server mode - verify connectivity and query config
                print(f"\n=== External Server Mode ===")
                print(f"  URL: {self._server_url}")

                if not await self._check_external_server():
                    raise RuntimeError(f"Cannot connect to external server at {self._server_url}")

                # Try to query server config for max_num_batched_tokens
                server_config = await self._query_server_config()
                best_tokens = server_config.get(
                    "max_num_batched_tokens", self.default_max_num_batched_tokens
                )

                if self.skip_param_search:
                    best_seqs = self.default_max_num_seqs
                    print(f"  max_num_seqs={best_seqs} (default, param search skipped)")
                else:
                    best_seqs = await self._find_optimal_concurrency()

                print(f"  max_num_seqs={best_seqs}, max_num_batched_tokens={best_tokens}\n")

            elif self.skip_param_search:
                best_seqs = self.default_max_num_seqs
                best_tokens = self.default_max_num_batched_tokens
                print("\n=== Skipping Parameter Search (using defaults) ===")
                print(f"  max_num_seqs={best_seqs}, max_num_batched_tokens={best_tokens}\n")
            else:
                best_seqs, best_tokens = await self._find_optimal_params()

            results = await self._run_fixed_benchmarks(best_seqs, best_tokens)

            hetero_result = await self._run_heterogeneous_benchmark(best_seqs, best_tokens)
            if hetero_result:
                results.append(hetero_result)

            # Extract KV cache - from server log (local) or metrics endpoint (external)
            if self.external_url:
                kv_cache_gib = await self._extract_kv_cache_from_metrics()
            else:
                kv_cache_gib = self._extract_kv_cache_gib()

            # Fall back to pre-computed value if runtime extraction failed
            if kv_cache_gib is None and self._precomputed_kv_cache_gib is not None:
                kv_cache_gib = self._precomputed_kv_cache_gib

            latency_opt, balanced, throughput_opt = self._calculate_recommendations(results)

            return BenchmarkSummary(
                model_id=self.model_id,
                gpu_type=self.gpu_type,
                gpu_count=self.gpu_count,
                max_model_len=self.max_model_len,
                utilization=self.utilization,
                best_max_num_seqs=best_seqs,
                best_max_num_batched_tokens=best_tokens,
                kv_cache_gib=kv_cache_gib,
                results=results,
                latency_optimized=latency_opt,
                balanced=balanced,
                throughput_optimized=throughput_opt,
            )

        finally:
            # Only stop server if we started it (not external mode)
            if not self.external_url:
                self._stop_server()

    async def _find_optimal_params(self) -> tuple[int, int]:
        """Find optimal max_num_seqs and max_num_batched_tokens via parameter search."""
        print("\n=== Phase 1: Parameter Search ===\n")

        best_score = 0
        best_seqs = 16
        best_tokens = 2048
        all_results = []

        test_isl, test_osl = 512, 256
        if test_isl + test_osl > self.max_model_len:
            test_isl = min(512, self.max_model_len // 2)
            test_osl = min(256, self.max_model_len - test_isl)

        for num_seqs in self.NUM_SEQS_OPTIONS:
            for num_tokens in self.NUM_BATCHED_TOKENS_OPTIONS:
                if num_tokens < num_seqs * (test_isl + test_osl) // 4:
                    continue

                print(f"  Testing max_num_seqs={num_seqs}, max_num_batched_tokens={num_tokens}")

                if not await self._start_server(num_seqs, num_tokens):
                    raise RuntimeError(
                        f"vLLM server failed to start with max_num_seqs={num_seqs}, "
                        f"max_num_batched_tokens={num_tokens}. Check {self.output_dir / 'vllm.log'}"
                    )

                result = await self._run_aiperf_benchmark(
                    test_isl, test_osl, num_seqs, num_tokens,
                    f"param_search_seqs{num_seqs}_tokens{num_tokens}",
                    num_prompts=10,
                )

                if result:
                    score = result.tokens_per_sec
                    print(f"    -> {result.tokens_per_sec:.0f} tok/s, "
                          f"TTFT p99={result.p99_ttft_ms:.0f}ms, "
                          f"E2EL p99={result.p99_e2el_ms:.0f}ms")

                    all_results.append({
                        "max_num_seqs": num_seqs,
                        "max_num_batched_tokens": num_tokens,
                        "tokens_per_sec": result.tokens_per_sec,
                        "p99_ttft_ms": result.p99_ttft_ms,
                        "p99_e2el_ms": result.p99_e2el_ms,
                    })

                    if score > best_score:
                        best_score = score
                        best_seqs = num_seqs
                        best_tokens = num_tokens

                self._stop_server()

        # Save all param search results
        param_search_file = self.output_dir / "param_search_results.json"
        with open(param_search_file, "w") as f:
            json.dump(all_results, f, indent=2)
        print(f"\n  All configurations saved to: {param_search_file}")

        print(f"\n  Best params: max_num_seqs={best_seqs}, max_num_batched_tokens={best_tokens}\n")
        return best_seqs, best_tokens

    async def _find_optimal_concurrency(self) -> int:
        """Find optimal concurrency (max_num_seqs) for an external server.

        Sweeps NUM_SEQS_OPTIONS against the external server using a short
        benchmark (10 prompts, ISL=512/OSL=256). Scores by tokens_per_sec.
        Unlike _find_optimal_params, this does not start/stop the server
        or sweep max_num_batched_tokens — the server is already running.
        """
        print("\n=== Concurrency Sweep (external server) ===\n")

        best_score = 0
        best_seqs = self.default_max_num_seqs
        all_results = []

        test_isl, test_osl = 512, 256
        if test_isl + test_osl > self.max_model_len:
            test_isl = min(512, self.max_model_len // 2)
            test_osl = min(256, self.max_model_len - test_isl)

        for num_seqs in self.NUM_SEQS_OPTIONS:
            print(f"  Testing concurrency={num_seqs}")

            result = await self._run_aiperf_benchmark(
                test_isl, test_osl, num_seqs, 0,
                f"concurrency_sweep_c{num_seqs}",
                num_prompts=10,
            )

            if result:
                score = result.tokens_per_sec
                print(f"    -> {result.tokens_per_sec:.0f} tok/s, "
                      f"TTFT p99={result.p99_ttft_ms:.0f}ms, "
                      f"E2EL p99={result.p99_e2el_ms:.0f}ms")

                all_results.append({
                    "concurrency": num_seqs,
                    "tokens_per_sec": result.tokens_per_sec,
                    "p99_ttft_ms": result.p99_ttft_ms,
                    "p99_e2el_ms": result.p99_e2el_ms,
                })

                if score > best_score:
                    best_score = score
                    best_seqs = num_seqs

        # Save sweep results
        sweep_file = self.output_dir / "concurrency_sweep_results.json"
        with open(sweep_file, "w") as f:
            json.dump(all_results, f, indent=2)
        print(f"\n  Sweep results saved to: {sweep_file}")

        print(f"\n  Best concurrency: {best_seqs}\n")
        return best_seqs

    async def _run_fixed_benchmarks(
        self, max_num_seqs: int, max_num_batched_tokens: int
    ) -> list[BenchmarkResult]:
        """Run benchmarks with fixed ISL/OSL combinations."""
        if self.external_url:
            print("\n=== Running ISL/OSL Benchmarks (external server) ===\n")
        else:
            print("\n=== Phase 2: Fixed ISL/OSL Benchmarks ===\n")
            if not self._is_server_running():
                if not await self._start_server(max_num_seqs, max_num_batched_tokens):
                    raise RuntimeError("Failed to start vLLM server for benchmarks")

        results = []
        for isl, osl in self.ISL_OSL_COMBINATIONS:
            if isl + osl > self.max_model_len:
                print(f"  SKIP: ISL={isl} + OSL={osl} exceeds max_model_len={self.max_model_len}")
                continue

            print(f"  Benchmarking ISL={isl}, OSL={osl}...")
            result = await self._run_aiperf_benchmark(
                isl, osl, max_num_seqs, max_num_batched_tokens, f"isl{isl}_osl{osl}",
            )
            if result:
                results.append(result)
                print(
                    f"    -> {result.throughput_req_per_sec:.1f} req/s, "
                    f"{result.tokens_per_sec:.0f} tok/s, {result.p99_e2el_ms:.0f}ms e2el"
                )

        return results

    async def _run_heterogeneous_benchmark(
        self, max_num_seqs: int, max_num_batched_tokens: int
    ) -> BenchmarkResult | None:
        """Run heterogeneous workload benchmark."""
        print("\n=== Phase 3: Heterogeneous Workload ===\n")

        avg_isl = 600
        avg_osl = 300

        if avg_isl + avg_osl > self.max_model_len:
            avg_osl = self.max_model_len - avg_isl
            if avg_osl < 50:
                avg_isl = self.max_model_len - 100
                avg_osl = 100

        print(f"  Running heterogeneous benchmark (avg ISL={avg_isl}, OSL={avg_osl})...")
        result = await self._run_aiperf_benchmark(
            avg_isl, avg_osl, max_num_seqs, max_num_batched_tokens, "heterogeneous",
        )
        if result:
            result.profile = "heterogeneous"
            print(
                f"    -> {result.throughput_req_per_sec:.1f} req/s, "
                f"{result.tokens_per_sec:.0f} tok/s, {result.p99_e2el_ms:.0f}ms e2el"
            )
        return result

    def _clear_gpu_cache(self):
        """Clear GPU and system caches to ensure consistent memory state between runs.
        
        On unified memory systems (like NVIDIA GB10), GPU and system RAM share the same
        pool, so dropping system caches frees memory for GPU allocation.
        """
        # Sync filesystem first to ensure no data loss
        try:
            subprocess.run(["sync"], timeout=10, capture_output=True)
        except (subprocess.TimeoutExpired, FileNotFoundError):
            pass
        
        # Drop system caches (pagecache, dentries, inodes)
        # This is safe: only drops *clean* cached pages, dirty pages are synced first
        # Requires root, so we try with sudo and ignore failures
        try:
            subprocess.run(
                ["sudo", "-n", "sh", "-c", "echo 3 > /proc/sys/vm/drop_caches"],
                timeout=10,
                capture_output=True,
            )
            print("  Dropped system caches")
        except (subprocess.TimeoutExpired, FileNotFoundError):
            pass
        
        # Clear PyTorch GPU cache
        try:
            import torch
            if torch.cuda.is_available():
                torch.cuda.empty_cache()
                torch.cuda.synchronize()
                print("  Cleared GPU cache")
        except ImportError:
            pass

    async def _warmup_server(self, num_requests: int = 3) -> bool:
        """Send warmup requests to initialize CUDA graphs and caches."""
        print(f"  Warming up server with {num_requests} requests...")
        async with httpx.AsyncClient(timeout=120.0) as client:
            for i in range(num_requests):
                try:
                    resp = await client.post(
                        f"{self._server_url}/v1/chat/completions",
                        json={
                            "model": self.model_id,
                            "messages": [{"role": "user", "content": "Hello, how are you?"}],
                            "max_tokens": 10,
                        },
                    )
                    if resp.status_code == 200:
                        print(f"    Warmup {i + 1}/{num_requests} complete")
                    else:
                        print(f"    Warmup {i + 1}/{num_requests} failed: {resp.status_code}")
                        return False
                except httpx.RequestError as e:
                    print(f"    Warmup {i + 1}/{num_requests} error: {e}")
                    return False
        print("  Server warmed up")
        return True

    async def _start_server(self, max_num_seqs: int, max_num_batched_tokens: int) -> bool:
        """Start vLLM server with given parameters."""
        self._stop_server()
        
        # Clear GPU cache before starting new server
        self._clear_gpu_cache()
        await asyncio.sleep(3)

        log_file = self.output_dir / "vllm.log"

        if self.use_container:
            return await self._start_container_server(
                max_num_seqs, max_num_batched_tokens, log_file
            )
        else:
            return await self._start_python_server(
                max_num_seqs, max_num_batched_tokens, log_file
            )

    async def _start_container_server(
        self, max_num_seqs: int, max_num_batched_tokens: int, log_file: Path
    ) -> bool:
        """Start vLLM server using Docker container."""
        # Build environment variables for container
        env_args = []
        for key, value in VLLM_ENV_CONTAINER.items():
            env_args.extend(["-e", f"{key}={value}"])

        # Build docker run command
        # Use CDI (Container Device Interface) syntax for GPU passthrough
        # --device nvidia.com/gpu=all works on modern NVIDIA container toolkit
        # while --gpus all may not work on all systems
        cmd = [
            "docker", "run",
            "--rm",
            "-d",  # detached mode
            "--device", "nvidia.com/gpu=all",
            "--ipc=host",
            "-p", f"{self.port}:8000",
            *env_args,
            self.container_image,
            "vllm", "serve", self.model_id,
            "--host", "0.0.0.0",
            "--port", "8000",
            "--tensor-parallel-size", str(self.gpu_count),
            "--max-model-len", str(self.max_model_len),
            "--max-num-seqs", str(max_num_seqs),
            "--max-num-batched-tokens", str(max_num_batched_tokens),
            "--gpu-memory-utilization", str(self.utilization),
            "--enable-prefix-caching",
            "--disable-log-requests",
            "--disable-log-stats",
        ]

        print(f"  Starting container: {self.container_image}")
        try:
            result = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
            if result.returncode != 0:
                print(f"  Failed to start container: {result.stderr}")
                return False
            
            self._container_id = result.stdout.strip()
            print(f"  Container started: {self._container_id[:12]}")
        except subprocess.TimeoutExpired:
            print("  Timeout starting container")
            return False

        # Wait for server to be ready
        return await self._wait_for_server_ready(log_file, is_container=True)

    async def _start_python_server(
        self, max_num_seqs: int, max_num_batched_tokens: int, log_file: Path
    ) -> bool:
        """Start vLLM server using Python (uv run vllm serve)."""
        cmd = [
            "uv",
            "run",
            "vllm",
            "serve",
            self.model_id,
            "--port",
            str(self.port),
            "--host",
            self._hostname,
            "--tensor-parallel-size",
            str(self.gpu_count),
            "--max-model-len",
            str(self.max_model_len),
            "--max-num-seqs",
            str(max_num_seqs),
            "--max-num-batched-tokens",
            str(max_num_batched_tokens),
            "--gpu-memory-utilization",
            str(self.utilization),
            "--enable-prefix-caching",
            "--disable-log-requests",
        ]

        env = os.environ.copy()
        env.update(VLLM_ENV_PYTHON)

        with open(log_file, "w") as f:
            self._server_process = subprocess.Popen(
                cmd,
                stdout=f,
                stderr=subprocess.STDOUT,
                preexec_fn=os.setsid,
                cwd=KV_ATLAS_DIR,
                env=env,
            )

        return await self._wait_for_server_ready(log_file, is_container=False)

    async def _wait_for_server_ready(self, log_file: Path, is_container: bool) -> bool:
        """Wait for the vLLM server to be ready."""
        print("  Waiting for server to be ready...")
        async with httpx.AsyncClient(timeout=10.0) as client:
            for i in range(60):
                try:
                    resp = await client.get(f"http://{self._hostname}:{self.port}/health")
                    if resp.status_code == 200:
                        print(f"  Server ready after {(i + 1) * 10}s")
                        # Warmup the server before benchmarking
                        if not await self._warmup_server():
                            print("  Warning: Server warmup failed, continuing anyway")
                        return True
                except httpx.RequestError:
                    pass

                # Check if server process/container died
                if is_container:
                    if self._container_id:
                        result = subprocess.run(
                            ["docker", "inspect", "-f", "{{.State.Running}}", self._container_id],
                            capture_output=True, text=True
                        )
                        if result.stdout.strip() != "true":
                            print(f"  Container died. Logs:")
                            logs = subprocess.run(
                                ["docker", "logs", "--tail", "50", self._container_id],
                                capture_output=True, text=True
                            )
                            print(logs.stdout[-2000:] if logs.stdout else logs.stderr[-2000:])
                            return False
                else:
                    if self._server_process and self._server_process.poll() is not None:
                        print(f"  Server process died. Check log: {log_file}")
                        return False

                await asyncio.sleep(10)

        print("  Server did not become ready within 10 minutes")
        return False

    def _stop_server(self):
        """Stop the vLLM server (container or process)."""
        if self._container_id:
            try:
                subprocess.run(
                    ["docker", "stop", self._container_id],
                    capture_output=True, timeout=30
                )
                print(f"  Stopped container: {self._container_id[:12]}")
            except (subprocess.TimeoutExpired, FileNotFoundError):
                try:
                    subprocess.run(
                        ["docker", "kill", self._container_id],
                        capture_output=True, timeout=10
                    )
                except Exception:
                    pass
            self._container_id = None

        if self._server_process:
            try:
                os.killpg(os.getpgid(self._server_process.pid), signal.SIGTERM)
                self._server_process.wait(timeout=10)
            except (ProcessLookupError, subprocess.TimeoutExpired):
                try:
                    os.killpg(os.getpgid(self._server_process.pid), signal.SIGKILL)
                except ProcessLookupError:
                    pass
            self._server_process = None

    async def _run_aiperf_benchmark(
        self,
        input_len: int,
        output_len: int,
        max_num_seqs: int,
        max_num_batched_tokens: int,
        run_name: str,
        num_prompts: int | None = None,
    ) -> BenchmarkResult | None:
        """Run a single benchmark using aiperf."""
        artifact_dir = self.output_dir / f"aiperf_{run_name}"
        artifact_dir.mkdir(parents=True, exist_ok=True)
        prompts = num_prompts or self.num_prompts

        # Use aiperf directly if on PATH (e.g. inside container), otherwise via uv
        import shutil

        aiperf_prefix = ["aiperf"] if shutil.which("aiperf") else ["uv", "run", "aiperf"]
        cmd = [
            *aiperf_prefix,
            "profile",
            "--model", self.model_id,
            "--url", self._server_url,
            "--endpoint-type", "chat",
            "--streaming",
            "--isl", str(input_len),
            "--osl", str(output_len),
            "--concurrency", str(max_num_seqs),
            "--request-count", str(prompts),
            "--goodput", f"request_latency:{self.max_latency_ms}",
            "--artifact-dir", str(artifact_dir),
            "--ui-type", "none",
        ]

        env = os.environ.copy()
        # aiperf doesn't need vLLM env vars, just run with current env

        try:
            result = subprocess.run(
                cmd,
                capture_output=True,
                text=True,
                timeout=600,
                cwd=KV_ATLAS_DIR,
                env=env,
            )

            log_file = artifact_dir / "aiperf_output.log"
            with open(log_file, "w") as f:
                f.write(result.stdout)
                f.write(result.stderr)

            if result.returncode != 0:
                print(f"    aiperf failed (exit {result.returncode}): {run_name}")
                stderr_lines = result.stderr.strip().split("\n")[-5:]
                for line in stderr_lines:
                    print(f"      {line}")
                return None

            return self._parse_aiperf_output(
                artifact_dir, input_len, output_len, max_num_seqs, max_num_batched_tokens
            )

        except subprocess.TimeoutExpired:
            print(f"    aiperf timed out after 600s: {run_name}")
            return None

    def _parse_aiperf_output(
        self,
        artifact_dir: Path,
        input_len: int,
        output_len: int,
        max_num_seqs: int,
        max_num_batched_tokens: int,
    ) -> BenchmarkResult | None:
        """Parse aiperf JSON output."""
        json_file = artifact_dir / "profile_export_aiperf.json"
        if not json_file.exists():
            print(f"    Warning: aiperf JSON output not found at {json_file}")
            return None

        try:
            with open(json_file) as f:
                data = json.load(f)

            throughput = data.get("request_throughput", {}).get("avg", 0)
            e2el = data.get("request_latency", {}).get("p99", 999999)
            ttft = data.get("time_to_first_token", {}).get("p99", 0)
            goodput = data.get("goodput", {}).get("avg", 0)
            output_throughput = data.get("output_token_throughput", {}).get("avg", 0)

            tokens_per_sec = output_throughput if output_throughput else throughput * output_len

            return BenchmarkResult(
                input_len=input_len,
                output_len=output_len,
                max_num_seqs=max_num_seqs,
                max_num_batched_tokens=max_num_batched_tokens,
                throughput_req_per_sec=throughput,
                p99_e2el_ms=e2el,
                tokens_per_sec=tokens_per_sec,
                p99_ttft_ms=ttft,
                goodput_req_per_sec=goodput,
            )

        except (json.JSONDecodeError, KeyError) as e:
            print(f"    Warning: Failed to parse aiperf output: {e}")
            return None

    def _extract_kv_cache_gib(self) -> float | None:
        """Extract KV cache size from server log."""
        log_file = self.output_dir / "vllm.log"
        if not log_file.exists():
            return None

        content = log_file.read_text()

        patterns = [
            r"KV cache[^:]*:\s*([\d.]+)\s*GiB",
            r"GPU KV cache size:\s*([\d.]+)\s*GiB",
            r"gpu_blocks:\s*(\d+)",
        ]

        for pattern in patterns:
            match = re.search(pattern, content, re.IGNORECASE)
            if match:
                value = float(match.group(1))
                if "blocks" in pattern.lower():
                    return value * GIB_PER_GPU_BLOCK
                return value

        return None

    def _calculate_recommendations(
        self, results: list[BenchmarkResult]
    ) -> tuple[BenchmarkResult | None, BenchmarkResult | None, BenchmarkResult | None]:
        """Calculate latency-optimized, balanced, and throughput-optimized recommendations."""
        if not results:
            return None, None, None

        max_tps = max(r.tokens_per_sec for r in results)

        latency_opt = min(results, key=lambda r: r.p99_e2el_ms)
        throughput_opt = max(results, key=lambda r: r.tokens_per_sec)

        def balanced_score(r: BenchmarkResult) -> float:
            tp_norm = r.tokens_per_sec / max_tps if max_tps > 0 else 0
            e2el_norm = 1 - (r.p99_e2el_ms / self.max_latency_ms)
            return tp_norm * 0.5 + e2el_norm * 0.5

        balanced = max(results, key=balanced_score)

        return latency_opt, balanced, throughput_opt
