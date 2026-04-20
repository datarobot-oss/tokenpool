"""Terminal output formatter using Rich."""

from rich.console import Console
from rich.panel import Panel
from rich.table import Table
from rich.text import Text

from ..core.models import AnalysisResult


def print_analysis(console: Console, result: AnalysisResult) -> None:
    """Print analysis result to terminal."""
    model = result.model

    # Header
    console.print()
    console.rule("[bold blue]KV Atlas - vLLM Configuration Advisor[/]")
    console.print()

    # Model Metadata
    _print_model_metadata(console, result)

    # GPU-specific output
    if result.gpu:
        _print_gpu_config(console, result)
        _print_vllm_command(console, result)
        _print_k8s_annotations(console, result)

    # GPU suggestions
    _print_gpu_suggestions(console, result)

    # Similar models (only with GPU)
    if result.gpu and result.similar_models:
        _print_similar_models(console, result)

    # Help text
    if not result.gpu:
        console.print()
        console.print(
            f"[dim]To analyze with a specific GPU:[/]\n"
            f'  [cyan]kv-atlas analyze "{model.model_id}" --gpu <gpu-type>[/]'
        )
    console.print()


def _print_model_metadata(console: Console, result: AnalysisResult) -> None:
    """Print model metadata section."""
    model = result.model

    table = Table(show_header=False, box=None, padding=(0, 2))
    table.add_column("Key", style="dim")
    table.add_column("Value")

    table.add_row("Model", f"[bold]{model.model_id}[/]")
    table.add_row("", "")
    table.add_row("Parameters", f"{model.num_params_b}B")
    table.add_row("Layers", str(model.num_layers))
    table.add_row("KV Heads", str(model.num_kv_heads))
    table.add_row("Head Dimension", str(model.head_dim))
    if model.is_moe:
        table.add_row("MoE Experts", str(model.num_experts))
    table.add_row("", "")
    table.add_row("Weight Precision", f"{model.bits_per_param} bits/param")
    table.add_row("Weight Size", f"~{model.weight_size_gib:.1f} GiB")
    table.add_row("KV Cache/Token", f"{model.kv_bytes_per_token:,} bytes")
    if model.release_date:
        table.add_row("Release Date", model.release_date)

    panel = Panel(table, title="[bold]Model Metadata[/]", border_style="blue")
    console.print(panel)


def _print_gpu_config(console: Console, result: AnalysisResult) -> None:
    """Print GPU configuration section."""
    gpu = result.gpu

    table = Table(show_header=False, box=None, padding=(0, 2))
    table.add_column("Key", style="dim")
    table.add_column("Value")

    table.add_row("GPU Type", f"[bold]{gpu.gpu_type}[/]")
    table.add_row("GPU Count", str(gpu.gpu_count))
    table.add_row("Memory per GPU", f"{gpu.memory_gib} GiB")
    table.add_row("Total Memory", f"{gpu.total_memory_gib} GiB")
    table.add_row("", "")

    usable_mem = gpu.total_memory_gib * result.utilization

    if result.context_source == "specified":
        table.add_row("Max Context", f"[green]{result.max_context:,}[/] tokens (specified)")
        table.add_row("Utilization", f"{result.utilization:.2f}")
        table.add_row("Usable Memory", f"{usable_mem:.1f} GiB")
    else:
        table.add_row("Utilization", f"{result.utilization:.2f} (specified)")
        table.add_row("Usable Memory", f"{usable_mem:.1f} GiB")
        # Show if memory capacity exceeds model's max_position_embeddings
        if result.memory_capacity_tokens and result.memory_capacity_tokens > result.max_context:
            # Calculate memory needed for model limit context
            kv_per_token_gib = result.model.kv_bytes_per_token / (1024**3)
            kv_for_model_limit = result.max_context * kv_per_token_gib
            table.add_row("", "")
            table.add_row("Max Context", f"[green]{result.max_context:,}[/] tokens (model limit)")
            table.add_row("KV Cache Used", f"{kv_for_model_limit:.1f} GiB")
            table.add_row("Memory Capacity", f"[dim]{result.memory_capacity_tokens:,} tokens[/]")
        else:
            table.add_row("Max Context", f"[green]{result.max_context:,}[/] tokens (derived)")

    if result.kv_cache_gib is not None:
        table.add_row("KV Cache Budget", f"{result.kv_cache_gib:.1f} GiB")
    if result.max_num_seqs is not None:
        table.add_row("Max Num Seqs", f"[green]{result.max_num_seqs}[/]")

    panel = Panel(table, title="[bold]GPU Configuration[/]", border_style="green")
    console.print(panel)


def _print_vllm_command(console: Console, result: AnalysisResult) -> None:
    """Print suggested vLLM command."""
    model = result.model
    gpu = result.gpu

    max_num_seqs_flag = ""
    if result.max_num_seqs is not None:
        max_num_seqs_flag = f" \\\n  --max-num-seqs {result.max_num_seqs}"

    kv_cache_flag = ""
    if model.kv_cache_dtype == "fp8":
        kv_cache_flag = " \\\n  --kv-cache-dtype fp8"

    cmd = f"""vllm serve {model.model_id} \\
  --tensor-parallel-size {gpu.gpu_count} \\
  --max-model-len {result.max_context} \\
  --gpu-memory-utilization {result.utilization}{max_num_seqs_flag}{kv_cache_flag} \\
  --enable-prefix-caching"""

    panel = Panel(
        Text(cmd, style="cyan"),
        title="[bold]Suggested vLLM Arguments[/]",
        border_style="yellow",
    )
    console.print(panel)


def _print_k8s_annotations(console: Console, result: AnalysisResult) -> None:
    """Print TokenPool K8s annotations block."""
    if not result.gpu or result.max_context is None:
        return

    gpu_type = f"nvidia-{result.gpu.gpu_type}"
    kv_cache = f"{result.kv_cache_gib:.0f}" if result.kv_cache_gib is not None else "0"
    max_concurrent = str(result.max_num_seqs) if result.max_num_seqs is not None else "1"

    lines = [
        f'tokens.datarobot.com/kv-cache-gib: "{kv_cache}"',
        f'tokens.datarobot.com/max-concurrent-requests: "{max_concurrent}"',
        f'tokens.datarobot.com/max-model-len: "{result.max_context}"',
        'tokens.datarobot.com/default-slo-ms: "500"',
        f'tokens.datarobot.com/model-name: "{result.model.model_id}"',
        f'tokens.datarobot.com/gpu-type: "{gpu_type}"',
    ]
    if result.model.release_date:
        lines.append(f'tokens.datarobot.com/model-release-date: "{result.model.release_date}"')
    yaml_block = "\n".join(lines)

    content = (
        f"[cyan]{yaml_block}[/]\n\n"
        "[dim]Note: tokens-per-second requires runtime benchmarking.\n"
        "Run [cyan]kv-atlas benchmark[/] to measure it.[/]"
    )

    panel = Panel(
        content,
        title="[bold]TokenPool K8s Annotations[/]",
        border_style="magenta",
    )
    console.print(panel)


def _print_gpu_suggestions(console: Console, result: AnalysisResult) -> None:
    """Print GPU suggestions table."""
    from ..core.memory import get_memory_requirements

    model = result.model
    min_mem, rec_mem = get_memory_requirements(model)

    # Header info
    console.print()
    console.print(f"[dim]Memory Requirements: Minimum ~{min_mem} GiB, Recommended ~{rec_mem} GiB[/]")  # noqa: E501
    console.print()

    # Single GPU table
    table = Table(title="Single GPU Options", show_header=True, header_style="bold")
    table.add_column("Status", justify="center")
    table.add_column("GPU", style="cyan")
    table.add_column("Memory", justify="right")
    table.add_column("Max Context", justify="right")

    for suggestion in result.gpu_suggestions:
        # Status styling
        if suggestion.status == "insufficient":
            status = "[red]✗[/]"
            ctx = "[dim]insufficient[/]"
        elif suggestion.status == "tight":
            status = "[yellow]![/]"
            ctx = f"{suggestion.max_context:,}" if suggestion.max_context else "-"
        else:
            status = "[green]✓[/]"
            ctx = f"{suggestion.max_context:,}" if suggestion.max_context else "-"

        # Mark current selection
        name = suggestion.gpu_type
        if suggestion.is_current:
            name = f"* {name}"

        table.add_row(status, name, f"{suggestion.memory_gib} GiB", ctx)

    console.print(table)

    if result.gpu:
        console.print("[dim](* = current selection)[/]")

    # Multi-GPU table
    from ..core.recommendations import get_multi_gpu_suggestions

    multi_gpu = get_multi_gpu_suggestions(model)
    if multi_gpu:
        console.print()
        table = Table(title="Multi-GPU Options", show_header=True, header_style="bold")
        table.add_column("Config")
        table.add_column("Memory", justify="right")
        table.add_column("Max Context", justify="right")

        for cfg in multi_gpu[:12]:
            table.add_row(
                f"{cfg.gpu_count}x {cfg.gpu_type}",
                f"{cfg.total_memory_gib} GiB",
                f"{cfg.max_context:,}",
            )

        console.print(table)


def _print_similar_models(console: Console, result: AnalysisResult) -> None:
    """Print similar models section."""
    if not result.similar_models:
        return

    console.print()

    # Group by category
    categories = {}
    for m in result.similar_models:
        cat = m.category
        if cat not in categories:
            categories[cat] = []
        categories[cat].append(m)

    category_titles = {
        "quantized": "Quantized Versions",
        "same_family": "Same Family",
        "similar_size": "Similar Size",
        "related": "Related Models",
    }

    for cat, models in categories.items():
        table = Table(title=category_titles.get(cat, cat), show_header=True, header_style="bold")
        table.add_column("Model", style="cyan")
        if cat == "quantized":
            table.add_column("Type", justify="center")
        table.add_column("Est. Memory", justify="right")
        table.add_column("Fits", justify="center")

        for m in models[:5]:
            fits = "[green]yes[/]" if m.fits else "[red]no[/]"
            if cat == "quantized":
                table.add_row(m.model_id, m.quant_type or "?", f"~{m.memory_gib:.1f} GiB", fits)
            else:
                table.add_row(m.model_id, f"~{m.memory_gib:.1f} GiB", fits)

        console.print(table)
        console.print()
