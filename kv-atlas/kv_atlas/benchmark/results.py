"""Benchmark result data models."""

from datetime import datetime, timezone

from pydantic import BaseModel


class BenchmarkResult(BaseModel):
    """Result from a single benchmark run."""

    input_len: int
    output_len: int
    max_num_seqs: int
    max_num_batched_tokens: int
    throughput_req_per_sec: float
    p99_e2el_ms: float
    tokens_per_sec: float
    p99_ttft_ms: float
    goodput_req_per_sec: float
    profile: str = "fixed"  # "fixed" or "heterogeneous"


class BenchmarkSummary(BaseModel):
    """Summary of benchmark results with recommendations."""

    model_id: str
    gpu_type: str
    gpu_count: int
    max_model_len: int
    utilization: float
    best_max_num_seqs: int
    best_max_num_batched_tokens: int
    kv_cache_gib: float | None = None

    # Results
    results: list[BenchmarkResult]

    # Recommendations
    latency_optimized: BenchmarkResult | None = None
    balanced: BenchmarkResult | None = None
    throughput_optimized: BenchmarkResult | None = None

    def get_vllm_command(self) -> str:
        """Generate vLLM serve command."""
        return f"""vllm serve {self.model_id} \\
  --tensor-parallel-size {self.gpu_count} \\
  --max-model-len {self.max_model_len} \\
  --max-num-seqs {self.best_max_num_seqs} \\
  --max-num-batched-tokens {self.best_max_num_batched_tokens} \\
  --gpu-memory-utilization {self.utilization} \\
  --enable-prefix-caching"""

    def get_k8s_annotations(self) -> dict[str, str]:
        """Generate TokenPool K8s annotations."""
        rec = self.balanced or self.latency_optimized or (self.results[0] if self.results else None)
        if not rec:
            return {}

        return {
            "tokens.datarobot.com/tokens-per-second": str(int(rec.tokens_per_sec)),
            "tokens.datarobot.com/kv-cache-gib": str(int(self.kv_cache_gib or 0)),
            "tokens.datarobot.com/max-concurrent-requests": str(self.best_max_num_seqs),
            "tokens.datarobot.com/max-model-len": str(self.max_model_len),
            "tokens.datarobot.com/default-slo-ms": str(int(rec.p99_ttft_ms)),
            "tokens.datarobot.com/model-name": self.model_id,
            "tokens.datarobot.com/gpu-type": self.gpu_type,
            "tokens.datarobot.com/benchmark": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        }
