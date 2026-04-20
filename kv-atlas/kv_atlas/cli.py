"""CLI entry point for KV Atlas."""

import asyncio
import json

import httpx
import typer
import yaml
from rich.console import Console

from .clients.huggingface import HuggingFaceClient
from .core.analyze import analyze_model as _analyze_model
from .core.gpu_catalog import get_gpu_memory
from .core.memory import calculate_kv_cache_gib, calculate_max_context
from .core.models import AnalysisResult
from .formatters.terminal import print_analysis

app = typer.Typer(
    name="kv-atlas",
    help="KV Atlas - vLLM configuration advisor for GPU memory and context length optimization",
    no_args_is_help=True,
)
console = Console()


async def analyze_model(
    model_id: str,
    gpu_type: str | None = None,
    gpu_count: int = 1,
    utilization: float | None = None,
    max_model_len: int | None = None,
    max_num_seqs: int | None = None,
    suggest_similar: bool = True,
    kv_cache_dtype: str = "auto",
) -> AnalysisResult:
    """Analyze a model and return configuration recommendations."""
    async with httpx.AsyncClient(timeout=30.0) as http_client:
        try:
            result = await _analyze_model(
                model_id=model_id,
                http_client=http_client,
                gpu_type=gpu_type,
                gpu_count=gpu_count,
                utilization=utilization,
                max_model_len=max_model_len,
                max_num_seqs=max_num_seqs,
                suggest_similar=suggest_similar,
                kv_cache_dtype=kv_cache_dtype,
            )
        except httpx.HTTPStatusError as e:
            if e.response.status_code == 404:
                raise typer.BadParameter(f"Model not found: {model_id}")
            raise
        except ValueError as e:
            raise typer.BadParameter(str(e))

        # CLI-specific warning for high utilization
        if max_model_len and result.utilization and result.utilization > 0.95:
            console.print(
                f"[yellow]Warning: Requested context {max_model_len} requires "
                f"{result.utilization:.0%} utilization (>95%)[/]"
            )

        return result


@app.command()
def analyze(
    model: str = typer.Argument(..., help="HuggingFace model ID or nim:<nim-id>"),
    gpu: str = typer.Option(None, "--gpu", "-g", help="GPU type (e.g., h100, a100-80gb)"),
    tp: int = typer.Option(1, "--tp", "-t", help="Tensor parallelism (number of GPUs)"),
    utilization: float = typer.Option(
        None, "--util", "-u", help="GPU memory utilization (0.1-0.95, default: 0.9)"
    ),
    max_len: int = typer.Option(
        None, "--max-len", "-l", help="Max context length"
    ),
    max_num_seqs: int = typer.Option(
        None, "--max-num-seqs", "-s", help="Max concurrent sequences (computes required utilization)"
    ),
    similar: bool = typer.Option(True, "--similar/--no-similar", help="Show similar models"),
    kv_cache_dtype: str = typer.Option(
        "auto", "--kv-cache-dtype", help="KV cache dtype: auto (bf16), fp8, bf16"
    ),
):
    """Analyze vLLM configuration for a model.

    Without --gpu: Shows GPU options and memory requirements.
    With --gpu: Shows full configuration and vLLM command.

    Use nim: prefix for NVIDIA NIM containers:
        kv-atlas analyze nim:meta/llama-3.1-8b-instruct

    Examples:
        kv-atlas analyze Qwen/Qwen3-8B
        kv-atlas analyze Qwen/Qwen3-8B --gpu h100
        kv-atlas analyze meta-llama/Llama-3.1-70B --gpu a100-80gb --tp 4
        kv-atlas analyze nim:meta/llama-3.1-8b-instruct
    """
    # Handle NIM prefix
    if model.lower().startswith("nim:"):
        nim_id = model[4:]
        asyncio.run(_analyze_nim(nim_id, gpu, tp, utilization or 0.9))
        return

    if utilization is not None and (utilization < 0.1 or utilization > 0.95):
        raise typer.BadParameter("Utilization must be between 0.1 and 0.95")

    if utilization is not None and max_num_seqs is not None:
        raise typer.BadParameter("Cannot specify both --util and --max-num-seqs")

    try:
        result = asyncio.run(
            analyze_model(
                model_id=model,
                gpu_type=gpu,
                gpu_count=tp,
                utilization=utilization,
                max_model_len=max_len,
                max_num_seqs=max_num_seqs,
                suggest_similar=similar,
                kv_cache_dtype=kv_cache_dtype,
            )
        )
        print_analysis(console, result)
    except httpx.HTTPError as e:
        console.print(f"[red]Error fetching model config: {e}[/]")
        raise typer.Exit(1)
    except Exception as e:
        console.print(f"[red]Error: {e}[/]")
        raise typer.Exit(1)


async def _analyze_nim(nim_id: str, gpu_type: str | None, gpu_count: int, utilization: float):
    """Analyze a NVIDIA NIM container."""
    from rich.panel import Panel
    from rich.table import Table

    from .core.nim_catalog import generate_nim_docker_command, get_nim_by_id
    from .core.recommendations import get_nim_gpu_suggestions

    nim = get_nim_by_id(nim_id)
    if not nim:
        console.print(f"[red]NIM not found: {nim_id}[/]")
        console.print("\nAvailable NIMs include:")
        from .core.nim_catalog import get_all_nims
        for n in get_all_nims()[:10]:
            console.print(f"  nim:{n.nim_id}")
        raise typer.Exit(1)

    # Fetch HuggingFace model details if available
    model_config = None
    if nim.hf_model_id:
        try:
            async with httpx.AsyncClient(timeout=30.0, follow_redirects=True) as http_client:
                hf_client = HuggingFaceClient(http_client)
                model_config = await hf_client.fetch_model_config(nim.hf_model_id)
        except Exception as e:
            console.print(f"[yellow]Warning: Could not fetch HF model details: {e}[/]")

    # Header
    console.print()
    console.print(f"[bold green]NVIDIA NIM: {nim.name}[/]")
    console.print()

    # Model specs
    if model_config:
        arch_info = model_config.architecture or "transformer"
        if model_config.is_moe:
            arch_info = f"MoE ({model_config.num_experts} experts)"

        console.print(f"[bold]Params:[/] {model_config.num_params_b:.1f}B  "
                     f"[bold]Layers:[/] {model_config.num_layers}  "
                     f"[bold]KV Heads:[/] {model_config.num_kv_heads}  "
                     f"[bold]Arch:[/] {arch_info}")
        console.print(f"[bold]Weights:[/] {model_config.weight_size_gib:.1f} GiB  "
                     f"[bold]KV/token:[/] {model_config.kv_bytes_per_token:,} bytes  "
                     f"[bold]Native max:[/] {model_config.max_seq_len:,} tok")
    else:
        console.print(f"[bold]Params:[/] {nim.params_b}B  [bold]Org:[/] {nim.organization}")

    console.print()

    # Features
    features = []
    if nim.tool_calling:
        features.append("Tool calling")
    if nim.lora_support:
        features.append("LoRA")
    if nim.min_gpus > 1:
        features.append(f"Min {nim.min_gpus} GPUs")
    if features:
        console.print(f"[bold]Features:[/] {', '.join(features)}")

    # Container
    console.print(f"[bold]Container:[/] nvcr.io/nim/{nim.nim_id}")
    console.print()

    # GPU config if specified
    if gpu_type and model_config:
        gpu_memory = get_gpu_memory(gpu_type)
        if gpu_memory:
            total_memory = gpu_memory * gpu_count
            usable_mem = total_memory * utilization
            max_context = calculate_max_context(gpu_memory, utilization, model_config, gpu_count)

            tp_info = f" (TP={gpu_count})" if gpu_count > 1 else ""
            console.print(f"[bold cyan]{gpu_type.upper()}[/] x{gpu_count}{tp_info}")
            mem_info = f"Memory: {total_memory} GiB total → {usable_mem:.1f} GiB usable"
            console.print(f"{mem_info} ({utilization:.0%})")
            console.print(f"[bold]Max context:[/] {max_context:,} tokens")
            console.print()

    # Docker command
    docker_cmd = generate_nim_docker_command(nim, gpu_count)
    console.print(Panel(docker_cmd, title="[bold]Docker Command[/]"))

    # GPU suggestions
    single_gpu, multi_gpu = get_nim_gpu_suggestions(
        model_config, nim.certified_profiles, utilization
    )

    # Single GPU table
    console.print()
    if model_config:
        from .core.memory import get_memory_requirements
        min_mem, rec_mem = get_memory_requirements(model_config)
        console.print(f"[bold]Single GPU Options[/] (min: {min_mem} GiB, rec: {rec_mem} GiB)")
    else:
        console.print("[bold]Single GPU Options[/]")

    table = Table(show_header=True, header_style="bold")
    table.add_column("Status")
    table.add_column("GPU")
    table.add_column("Memory", justify="right")
    table.add_column("Max Context", justify="right")
    table.add_column("Certified")

    for s in single_gpu:
        if s.status == "insufficient":
            status = "[red]✗[/]"
            ctx = "[dim]insufficient[/]"
        elif s.status == "tight":
            status = "[yellow]![/]"
            ctx = f"{s.max_context:,}" if s.max_context else "[dim]tight[/]"
        else:
            status = "[green]✓[/]"
            ctx = f"{s.max_context:,}" if s.max_context else "OK"

        if s.is_certified:
            profile = s.certified_profile.lower() if s.certified_profile else "throughput"
            cert = f"[cyan]✓ {s.certified_precision} {profile}[/]"
        else:
            cert = ""
        table.add_row(status, s.gpu_type, f"{s.memory_gib} GiB", ctx, cert)

    console.print(table)

    # Multi-GPU table - sorted by max context descending
    if multi_gpu:
        console.print()
        console.print("[bold]Multi-GPU Options[/]")

        table2 = Table(show_header=True, header_style="bold")
        table2.add_column("Config")
        table2.add_column("Memory", justify="right")
        table2.add_column("Max Context", justify="right")
        table2.add_column("Certified")

        # Show all configs sorted by max context (already sorted from get_nim_gpu_suggestions)
        for s in multi_gpu[:12]:
            ctx = f"{s.max_context:,}" if s.max_context else "?"
            if s.is_certified:
                profile = s.certified_profile.lower() if s.certified_profile else "throughput"
                cert = f"[cyan]✓ {s.certified_precision} {profile}[/]"
            else:
                cert = ""
            table2.add_row(f"{s.gpu_count}x {s.gpu_type}", f"{s.memory_gib} GiB", ctx, cert)

        console.print(table2)

    # Open-source HuggingFace version
    if nim.hf_model_id:
        console.print()
        console.print("[bold]Open-Source Version[/]")
        console.print(f"  :hugging_face: {nim.hf_model_id}")
        console.print(f"  [dim]kv-atlas analyze {nim.hf_model_id}[/]")

    # Similar NIMs
    from .core.nim_catalog import get_similar_nims
    similar_nims = get_similar_nims(nim)
    if similar_nims:
        console.print()
        console.print("[bold]Similar NIMs[/]")
        for s in similar_nims[:4]:
            console.print(f"  nim:{s.nim_id} ({s.params_b}B)")

    console.print()
    console.print("[dim]Requires NGC API key. Set NGC_API_KEY env var.[/]")


@app.command()
def gpus():
    """List all supported GPU types."""
    from .core.gpu_catalog import get_all_gpus_sorted

    console.print()
    console.print("[bold]Supported GPU Types[/]")
    console.print()

    for gpu_type, memory in get_all_gpus_sorted():
        console.print(f"  {gpu_type:20} {memory:4} GiB")

    console.print()


@app.command()
def benchmark(
    model: str = typer.Argument(None, help="HuggingFace model ID (e.g., Qwen/Qwen3-8B)"),
    url: str = typer.Option(None, "--url", help="URL of existing vLLM server (skips local startup)"),
    gpu: str = typer.Option(None, "--gpu", "-g", help="GPU type (auto-detected if not set)"),
    tp: int = typer.Option(1, "--tp", "-t", help="Tensor parallelism (number of GPUs)"),
    utilization: float = typer.Option(0.9, "--util", "-u", help="GPU memory utilization (ignored with --url)"),
    max_len: int = typer.Option(None, "--max-len", "-l", help="Max context length (auto-derived)"),
    port: int = typer.Option(8004, "--port", "-p", help="vLLM server port (ignored with --url)"),
    max_latency: int = typer.Option(500, "--max-latency", help="P99 E2E latency target in ms"),
    num_prompts: int = typer.Option(200, "--num-prompts", help="Number of prompts per benchmark"),
    output_dir: str = typer.Option(None, "--output", "-o", help="Output directory for results"),
    skip_param_search: bool = typer.Option(
        False, "--skip-param-search", "-s", help="Skip parameter search, use defaults (faster)"
    ),
    max_num_seqs: int = typer.Option(4, "--max-num-seqs", help="Default max_num_seqs"),
    max_num_batched_tokens: int = typer.Option(
        512, "--max-num-batched-tokens", help="Default max_num_batched_tokens if skipping search"
    ),
    container: bool = typer.Option(
        False, "--container", "-c", help="Use Docker container instead of Python vLLM"
    ),
    container_image: str = typer.Option(
        None, "--container-image", help="Docker image (default: nvcr.io/nvidia/vllm:25.12.post1-py3)"
    ),
    remote: str = typer.Option(
        None, "--remote", help="Resource name to benchmark remotely as a Kubernetes Job"
    ),
    namespace: str = typer.Option(
        "token-factory", "--namespace", "-n", help="Kubernetes namespace (used with --remote)"
    ),
    resource_kind: str = typer.Option(
        None, "--resource-kind",
        help="Resource kind: Deployment or DynamoGraphDeployment (auto-detected if not set)",
    ),
    kv_atlas_image: str = typer.Option(
        "localhost:5000/kv-atlas:latest",
        "--kv-atlas-image",
        help="kv-atlas container image (used with --remote)",
    ),
    deployment_name: str = typer.Option(
        None,
        "--deployment-name",
        help="Kubernetes resource to patch with benchmark annotations",
    ),
    deployment_namespace: str = typer.Option(
        None,
        "--deployment-namespace",
        help="Namespace of the resource to patch (defaults to --namespace)",
    ),
    kv_cache_dtype: str = typer.Option(
        "auto", "--kv-cache-dtype", help="KV cache dtype: auto (bf16), fp8, bf16"
    ),
):
    """Run vLLM benchmarks to find optimal configuration.

    Four modes of operation:

    1. Python mode (default): Uses 'uv run vllm serve' to start a Python-based
       vLLM server. Runs parameter search and outputs optimal settings.

    2. Container mode (--container): Uses 'docker run' with the NVIDIA vLLM
       container (FLASHINFER backend, torch.compile enabled). Better for
       production benchmarks on supported GPUs (Blackwell, etc).

    3. External mode (--url): Benchmarks an existing vLLM server. Skips server
       startup and parameter search. Use this to benchmark deployed servers.

    4. Remote mode (--remote): Submits the benchmark as a Kubernetes Job.
       Reads vLLM config from the Deployment spec, renders a Job manifest,
       and streams logs. No local GPU or aiperf install needed.

    Examples:
        # Python mode - starts vLLM via uv
        kv-atlas benchmark Qwen/Qwen3-8B
        kv-atlas benchmark Qwen/Qwen3-8B --gpu h100 --tp 2

        # Container mode - starts vLLM via docker
        kv-atlas benchmark Qwen/Qwen3-8B --container --gpu gb10

        # External mode - benchmark existing server
        kv-atlas benchmark Qwen/Qwen3-8B --url http://localhost:8000 --gpu gb10

        # Remote mode - submit as K8s Job
        kv-atlas benchmark --remote tokenpool-backend-69a6ed4ae922b8bdde08a999
        kv-atlas benchmark --remote tokenpool-backend-69a6ed4ae922b8bdde08a999 -n my-ns
    """
    # Remote mode — submit benchmark as a Kubernetes Job
    if remote:
        from .benchmark.remote import run_remote_benchmark

        if model:
            console.print(
                "[yellow]Warning: --remote reads model from the resource spec; "
                "ignoring positional model argument.[/]"
            )

        run_remote_benchmark(
            deployment=remote,
            namespace=namespace,
            max_latency=max_latency,
            num_prompts=num_prompts,
            kv_atlas_image=kv_atlas_image,
            resource_kind=resource_kind,
        )
        return

    # All other modes require model
    if not model:
        raise typer.BadParameter(
            "MODEL is required unless using --remote. "
            "Example: kv-atlas benchmark Qwen/Qwen3-8B"
        )

    from pathlib import Path

    from rich.panel import Panel
    from rich.table import Table

    from .benchmark.gpu_detect import detect_gpu_type, get_gpu_count
    from .benchmark.runner import BenchmarkRunner

    # External server mode validation
    if url:
        console.print(f"[bold]External server mode:[/] {url}")
        if not gpu:
            console.print("[red]Error: --gpu is required in external mode for annotation generation.[/]")
            console.print("Example: kv-atlas benchmark Qwen/Qwen3-8B --url http://localhost:8000 --gpu gb10")
            raise typer.Exit(1)
        gpu_memory = get_gpu_memory(gpu)
        if not gpu_memory:
            console.print(f"[red]Error: Unknown GPU type: {gpu}[/]")
            console.print("Run 'kv-atlas gpus' to see available GPU types.")
            raise typer.Exit(1)
    else:
        # Local mode - validate GPU type
        if gpu:
            gpu_memory = get_gpu_memory(gpu)
            if not gpu_memory:
                console.print(f"[red]Error: Unknown GPU type: {gpu}[/]")
                console.print("Run 'kv-atlas gpus' to see available GPU types.")
                raise typer.Exit(1)
        else:
            # Auto-detect GPU if not specified
            console.print("[dim]Auto-detecting GPU...[/]")
            gpu = detect_gpu_type()
            if not gpu:
                console.print("[red]Error: Could not auto-detect GPU type.[/]")
                console.print("Please specify with --gpu (e.g., --gpu h100)")
                console.print("Run 'kv-atlas gpus' to see available GPU types.")
                raise typer.Exit(1)
            console.print(f"[green]Detected GPU: {gpu}[/]")
            gpu_memory = get_gpu_memory(gpu)

        # Get available GPU count (skip if nvidia-smi not available) - only for local mode
        available_gpus = get_gpu_count()
        if available_gpus > 0 and tp > available_gpus:
            console.print(
                f"[yellow]Warning: Requested {tp} GPUs but only {available_gpus} available.[/]"
            )
            tp = available_gpus

    # Fetch model config and derive max_model_len if not specified
    console.print(f"\n[bold]Fetching model configuration for {model}...[/]")

    memory_capacity_tokens: int | None = None
    computed_kv_cache_gib: float | None = None

    async def get_max_len():
        nonlocal memory_capacity_tokens, computed_kv_cache_gib
        async with httpx.AsyncClient(timeout=30.0) as client:
            hf = HuggingFaceClient(client)
            model_config = await hf.fetch_model_config(model)

            if kv_cache_dtype != "auto":
                model_config = model_config.model_copy(update={"kv_cache_dtype": kv_cache_dtype})

            computed_kv_cache_gib = calculate_kv_cache_gib(gpu_memory, utilization, model_config, tp)

            if max_len:
                return max_len, model_config.max_seq_len

            memory_capacity = calculate_max_context(gpu_memory, utilization, model_config, tp)
            memory_capacity_tokens = memory_capacity
            model_max = model_config.max_seq_len

            if model_max > 0 and memory_capacity > model_max:
                console.print(f"[dim]Memory capacity: {memory_capacity:,} tokens[/]")
                console.print(f"[dim]Model max_position_embeddings: {model_max:,} (capping to this)[/]")
                return model_max, model_max
            else:
                console.print(f"[dim]Derived max_model_len: {memory_capacity:,}[/]")
                return memory_capacity, model_max

    try:
        final_max_len, model_max_seq = asyncio.run(get_max_len())
    except Exception as e:
        console.print(f"[red]Error fetching model config: {e}[/]")
        raise typer.Exit(1)

    # Set up output directory
    output_path = Path(output_dir) if output_dir else None

    # Print configuration
    console.print()
    config_table = Table(show_header=False, box=None)
    config_table.add_column("Key", style="dim")
    config_table.add_column("Value")
    config_table.add_row("Model", model)
    if url:
        config_table.add_row("Server URL", url)
        config_table.add_row("Mode", "[cyan]External[/] (server already running)")
    elif container:
        img = container_image or "nvcr.io/nvidia/vllm:25.12.post1-py3"
        config_table.add_row("Mode", f"[green]Container[/] ({img})")
    else:
        config_table.add_row("Mode", "[yellow]Python[/] (uv run vllm serve)")
    config_table.add_row("GPU", f"{gpu} x{tp}")
    config_table.add_row("Memory", f"{gpu_memory * tp} GiB total")
    if not url:
        config_table.add_row("Utilization", f"{utilization:.0%}")
    config_table.add_row("Max Context", f"{final_max_len:,}")
    if memory_capacity_tokens and memory_capacity_tokens > final_max_len:
        config_table.add_row("Memory Capacity", f"{memory_capacity_tokens:,} tokens (unused)")
    config_table.add_row("Latency Target", f"{max_latency}ms")
    console.print(Panel(config_table, title="[bold]Benchmark Configuration[/]"))

    # Run benchmarks
    runner = BenchmarkRunner(
        model_id=model,
        gpu_type=gpu,
        gpu_count=tp,
        max_model_len=final_max_len,
        utilization=utilization,
        port=port,
        max_latency_ms=max_latency,
        num_prompts=num_prompts,
        output_dir=output_path,
        skip_param_search=skip_param_search,
        default_max_num_seqs=max_num_seqs,
        default_max_num_batched_tokens=max_num_batched_tokens,
        external_url=url,
        use_container=container,
        container_image=container_image,
        kv_cache_gib=computed_kv_cache_gib,
    )

    try:
        summary = asyncio.run(runner.run())
    except Exception as e:
        console.print(f"[red]Benchmark failed: {e}[/]")
        raise typer.Exit(1)

    # Print results
    console.print()
    console.print(Panel("[bold green]Benchmark Complete[/]"))

    # Results table
    results_table = Table(title="Benchmark Results")
    results_table.add_column("ISL", justify="right")
    results_table.add_column("OSL", justify="right")
    results_table.add_column("Throughput", justify="right")
    results_table.add_column("P99 E2EL", justify="right")
    results_table.add_column("Tokens/s", justify="right")
    results_table.add_column("Profile")

    for r in summary.results:
        latency_style = "green" if r.p99_e2el_ms <= max_latency else "red"
        results_table.add_row(
            str(r.input_len),
            str(r.output_len),
            f"{r.throughput_req_per_sec:.1f} req/s",
            f"[{latency_style}]{r.p99_e2el_ms:.0f}ms[/]",
            f"{r.tokens_per_sec:.0f}",
            r.profile,
        )

    console.print(results_table)

    # Recommendations
    console.print()
    console.print("[bold]Recommendations:[/]")
    if summary.latency_optimized:
        r = summary.latency_optimized
        console.print(
            f"  [cyan]Latency-optimized:[/] ISL={r.input_len}, OSL={r.output_len} "
            f"({r.p99_e2el_ms:.0f}ms, {r.tokens_per_sec:.0f} tok/s)"
        )
    if summary.balanced:
        r = summary.balanced
        console.print(
            f"  [green]Balanced (recommended):[/] ISL={r.input_len}, OSL={r.output_len} "
            f"({r.p99_e2el_ms:.0f}ms, {r.tokens_per_sec:.0f} tok/s)"
        )
    if summary.throughput_optimized:
        r = summary.throughput_optimized
        console.print(
            f"  [yellow]Throughput-optimized:[/] ISL={r.input_len}, OSL={r.output_len} "
            f"({r.p99_e2el_ms:.0f}ms, {r.tokens_per_sec:.0f} tok/s)"
        )

    # vLLM command
    console.print()
    console.print(Panel(summary.get_vllm_command(), title="[bold]vLLM Command[/]"))

    # K8s annotations
    annotations = summary.get_k8s_annotations()
    if annotations:
        ann_text = "\n".join(f"    {k}: \"{v}\"" for k, v in annotations.items())
        console.print()
        console.print(
            Panel(f"metadata:\n  annotations:\n{ann_text}", title="[bold]TokenPool Annotations[/]")
        )

    # Patch resource annotations if requested
    if deployment_name and annotations:
        from .benchmark.remote import patch_resource_annotations

        patch_ns = deployment_namespace or namespace
        kind = resource_kind or "Deployment"
        try:
            patch_resource_annotations(deployment_name, patch_ns, annotations, resource_kind=kind)
        except Exception as e:
            console.print(f"[red]Failed to patch {kind} annotations: {e}[/]")

    # Save outputs to files
    output_dir = runner.output_dir

    # Save full benchmark summary as JSON
    summary_file = output_dir / "benchmark_summary.json"
    with open(summary_file, "w") as f:
        json.dump(summary.model_dump(), f, indent=2)

    # Save K8s annotations as YAML
    if annotations:
        annotations_file = output_dir / "tokenpool_annotations.yaml"
        with open(annotations_file, "w") as f:
            yaml.dump({"metadata": {"annotations": annotations}}, f, default_flow_style=False)

    # Save vLLM args for easy consumption by deployment scripts
    vllm_args_file = output_dir / "vllm_args.env"
    with open(vllm_args_file, "w") as f:
        f.write(f"MODEL={summary.model_id}\n")
        f.write(f"MAX_MODEL_LEN={summary.max_model_len}\n")
        f.write(f"MAX_NUM_SEQS={summary.best_max_num_seqs}\n")
        f.write(f"MAX_NUM_BATCHED_TOKENS={summary.best_max_num_batched_tokens}\n")
        f.write(f"GPU_UTIL={summary.utilization}\n")
        f.write(f"GPU_COUNT={summary.gpu_count}\n")
        if annotations:
            tps = annotations.get("tokens.datarobot.com/tokens-per-second", "0")
            kv = annotations.get("tokens.datarobot.com/kv-cache-gib", "0")
            slo = annotations.get("tokens.datarobot.com/default-slo-ms", "500")
            f.write(f"TOKENS_PER_SEC={tps}\n")
            f.write(f"KV_CACHE_GIB={kv}\n")
            f.write(f"DEFAULT_SLO_MS={slo}\n")

    # Output location
    console.print()
    console.print(f"[dim]Results saved to: {output_dir}[/]")
    console.print("[dim]  - benchmark_summary.json (full results)[/]")
    console.print("[dim]  - tokenpool_annotations.yaml (K8s annotations)[/]")
    console.print("[dim]  - vllm_args.env (deployment parameters)[/]")


if __name__ == "__main__":
    app()
