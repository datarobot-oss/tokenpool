"""Slack Block Kit formatter."""

from ..core.memory import get_memory_requirements
from ..core.models import AnalysisResult, ModelConfig
from ..core.nim_catalog import NIMModel
from ..core.recommendations import get_multi_gpu_suggestions


def format_analysis_blocks(
    result: AnalysisResult, nim_suggestion: NIMModel | None = None
) -> list[dict]:
    """Format analysis result as Slack Block Kit blocks."""
    blocks = []
    model = result.model

    # Header with model name
    blocks.append({
        "type": "header",
        "text": {"type": "plain_text", "text": f":robot_face: {model.model_id}", "emoji": True},
    })

    # Model specs in a compact format
    arch_info = model.architecture or "transformer"
    if model.is_moe:
        arch_info = f"MoE ({model.num_experts} experts)"

    specs = (
        f":brain: *Params:* {model.num_params_b}B  "
        f":bricks: *Layers:* {model.num_layers}  "
        f":key: *KV Heads:* {model.num_kv_heads}  "
        f":gear: *Arch:* {arch_info}\n"
        f":package: *Weights:* {model.weight_size_gib:.1f} GiB  "
        f":floppy_disk: *KV/token:* {model.kv_bytes_per_token:,} bytes  "
        f":scroll: *Native max:* {model.max_seq_len:,} tok"
    )
    blocks.append({"type": "section", "text": {"type": "mrkdwn", "text": specs}})

    # GPU configuration (if provided)
    if result.gpu:
        gpu = result.gpu
        usable_mem = gpu.total_memory_gib * result.utilization

        blocks.append({"type": "divider"})

        # GPU config header
        tp_info = f" · TP={gpu.gpu_count}" if gpu.gpu_count > 1 else ""
        gpu_header = (
            f":zap: *{gpu.gpu_type.upper()}* x{gpu.gpu_count}{tp_info}\n"
            f"Memory: {gpu.total_memory_gib} GiB total → "
            f"{usable_mem:.1f} GiB usable ({result.utilization:.0%})"
        )
        blocks.append({"type": "section", "text": {"type": "mrkdwn", "text": gpu_header}})

        # Derived config
        ctx_note = " _(user specified)_" if result.context_source == "specified" else ""
        config = f":dart: *Max context:* `{result.max_context:,}` tokens{ctx_note}"
        blocks.append({"type": "section", "text": {"type": "mrkdwn", "text": config}})

        # vLLM command - clean copyable block
        blocks.append({
            "type": "section",
            "text": {"type": "mrkdwn", "text": ":terminal: *vLLM Command*"},
        })
        cmd = (
            f"vllm serve {model.model_id} \\\n"
            f"  --tensor-parallel-size {gpu.gpu_count} \\\n"
            f"  --max-model-len {result.max_context} \\\n"
            f"  --gpu-memory-utilization {result.utilization} \\\n"
            f"  --enable-prefix-caching"
        )
        blocks.append({
            "type": "rich_text",
            "elements": [{
                "type": "rich_text_preformatted",
                "elements": [{"type": "text", "text": cmd}],
            }],
        })

    # GPU suggestions
    blocks.append({"type": "divider"})
    min_mem, rec_mem = get_memory_requirements(model)

    blocks.append({
        "type": "section",
        "text": {
            "type": "mrkdwn",
            "text": f":bar_chart: *Single GPU Options* (min: {min_mem} GiB, rec: {rec_mem} GiB)",
        },
    })

    # Format GPU table with aligned columns
    gpu_lines = []
    for s in result.gpu_suggestions:
        if s.status == "insufficient":
            status = ":x:"
            ctx = "insufficient"
        elif s.status == "tight":
            status = ":warning:"
            ctx = f"{s.max_context:,} tok" if s.max_context else "tight fit"
        else:
            status = ":white_check_mark:"
            ctx = f"{s.max_context:,} tok" if s.max_context else "OK"

        current = " :point_left:" if s.is_current else ""
        gpu_lines.append(f"{status} `{s.gpu_type:<12}` {s.memory_gib:>3} GiB → {ctx}{current}")

    blocks.append({
        "type": "section",
        "text": {"type": "mrkdwn", "text": "\n".join(gpu_lines)},
    })

    # Multi-GPU options
    multi_gpu = get_multi_gpu_suggestions(model)
    if multi_gpu:
        blocks.append({
            "type": "section",
            "text": {"type": "mrkdwn", "text": ":rocket: *Multi-GPU Options*"},
        })

        multi_lines = []
        for cfg in multi_gpu[:6]:
            multi_lines.append(
                f":white_check_mark: `{cfg.gpu_count}x {cfg.gpu_type:<8}` "
                f"{cfg.total_memory_gib:>3} GiB → {cfg.max_context:,} tok"
            )

        blocks.append({
            "type": "section",
            "text": {"type": "mrkdwn", "text": "\n".join(multi_lines)},
        })

    # Similar models (if GPU provided) - grouped by category
    if result.gpu and result.similar_models:
        blocks.append({"type": "divider"})

        # Group by category
        categories: dict[str, list] = {}
        for m in result.similar_models:
            if m.category not in categories:
                categories[m.category] = []
            categories[m.category].append(m)

        category_labels = {
            "quantized": ":package: *Quantized Versions*",
            "same_family": ":family: *Same Family*",
            "similar_size": ":scales: *Similar Size*",
            "related": ":link: *Related Models*",
        }

        for cat, models in categories.items():
            if not models:
                continue

            blocks.append({
                "type": "section",
                "text": {"type": "mrkdwn", "text": category_labels.get(cat, f"*{cat}*")},
            })

            lines = []
            for m in models[:4]:
                fits = ":white_check_mark:" if m.fits else ":x:"
                if cat == "quantized" and m.quant_type:
                    lines.append(f"{fits} `{m.model_id}` — {m.quant_type}, {m.memory_gib:.1f} GiB")
                else:
                    lines.append(f"{fits} `{m.model_id}` — {m.memory_gib:.1f} GiB")

            blocks.append({
                "type": "section",
                "text": {"type": "mrkdwn", "text": "\n".join(lines)},
            })

    # NIM suggestion
    if nim_suggestion:
        blocks.append({"type": "divider"})
        nim_features = []
        if nim_suggestion.tool_calling:
            nim_features.append("tool calling")
        if nim_suggestion.lora_support:
            nim_features.append("LoRA")
        features_str = f" ({', '.join(nim_features)})" if nim_features else ""

        blocks.append({
            "type": "section",
            "text": {
                "type": "mrkdwn",
                "text": (
                    f":nvidia: *NVIDIA NIM Available*\n"
                    f"`{nim_suggestion.nim_id}`{features_str}\n"
                    f"_Try: `/kv-atlas nim:{nim_suggestion.nim_id}`_"
                ),
            },
        })

    # Footer hint if no GPU specified
    if not result.gpu:
        blocks.append({"type": "divider"})
        blocks.append({
            "type": "context",
            "elements": [{
                "type": "mrkdwn",
                "text": f":point_right: `/kv-atlas {model.model_id} <gpu> [count]` for full config",
            }],
        })

    return blocks


def format_error_blocks(error: str, model_id: str | None = None) -> list[dict]:
    """Format error message as Slack blocks."""
    blocks = [
        {
            "type": "header",
            "text": {"type": "plain_text", "text": ":warning: KV Atlas Error", "emoji": True},
        },
        {"type": "section", "text": {"type": "mrkdwn", "text": f"```{error}```"}},
    ]

    if model_id:
        blocks.append({
            "type": "context",
            "elements": [{"type": "mrkdwn", "text": f"Model: `{model_id}`"}],
        })

    return blocks


def format_nim_blocks(
    nim: NIMModel,
    docker_cmd: str,
    gpu_type: str | None,
    gpu_count: int,
    model_config: ModelConfig | None = None,
) -> list[dict]:
    """Format NIM analysis as Slack blocks - matches HF format."""
    from ..core.gpu_catalog import get_gpu_memory
    from ..core.memory import calculate_max_context
    from ..core.recommendations import get_nim_gpu_suggestions

    blocks = []

    # Header with model name (same style as HF)
    blocks.append({
        "type": "header",
        "text": {"type": "plain_text", "text": f":nvidia: {nim.name}", "emoji": True},
    })

    # Model specs - same compact format as HF output
    if model_config:
        arch_info = model_config.architecture or "transformer"
        if model_config.is_moe:
            arch_info = f"MoE ({model_config.num_experts} experts)"

        specs = (
            f":brain: *Params:* {model_config.num_params_b:.1f}B  "
            f":bricks: *Layers:* {model_config.num_layers}  "
            f":key: *KV Heads:* {model_config.num_kv_heads}  "
            f":gear: *Arch:* {arch_info}\n"
            f":package: *Weights:* {model_config.weight_size_gib:.1f} GiB  "
            f":floppy_disk: *KV/token:* {model_config.kv_bytes_per_token:,} bytes  "
            f":scroll: *Native max:* {model_config.max_seq_len:,} tok"
        )
    else:
        # Fallback if HF fetch failed
        specs = (
            f":brain: *Params:* {nim.params_b}B  "
            f":office: *Organization:* {nim.organization}"
        )

    blocks.append({"type": "section", "text": {"type": "mrkdwn", "text": specs}})

    # GPU configuration (if provided) - same style as HF
    utilization = 0.9
    if gpu_type and model_config:
        gpu_memory = get_gpu_memory(gpu_type)
        if gpu_memory:
            total_memory = gpu_memory * gpu_count
            usable_mem = total_memory * utilization
            max_context = calculate_max_context(gpu_memory, utilization, model_config, gpu_count)

            blocks.append({"type": "divider"})

            # GPU config header
            tp_info = f" · TP={gpu_count}" if gpu_count > 1 else ""
            gpu_header = (
                f":zap: *{gpu_type.upper()}* x{gpu_count}{tp_info}\n"
                f"Memory: {total_memory} GiB total → "
                f"{usable_mem:.1f} GiB usable ({utilization:.0%})"
            )
            blocks.append({"type": "section", "text": {"type": "mrkdwn", "text": gpu_header}})

            # Derived config - max context
            config = f":dart: *Max context:* `{max_context:,}` tokens"
            blocks.append({"type": "section", "text": {"type": "mrkdwn", "text": config}})

    # NIM container info section
    blocks.append({"type": "divider"})

    features = []
    if nim.tool_calling:
        features.append(":white_check_mark: Tool calling")
    if nim.lora_support:
        features.append(":white_check_mark: LoRA")
    if nim.min_gpus > 1:
        features.append(f":warning: Min {nim.min_gpus} GPUs")

    nim_info = f":nvidia: *Container:* `nvcr.io/nim/{nim.nim_id}`"
    if features:
        nim_info += f"\n{' · '.join(features)}"

    blocks.append({"type": "section", "text": {"type": "mrkdwn", "text": nim_info}})

    # Docker command (same style as vLLM command in HF output)
    blocks.append({
        "type": "section",
        "text": {"type": "mrkdwn", "text": ":terminal: *Docker Command*"},
    })
    blocks.append({
        "type": "rich_text",
        "elements": [{
            "type": "rich_text_preformatted",
            "elements": [{"type": "text", "text": docker_cmd}],
        }],
    })

    # GPU suggestions with NVIDIA certified indicators
    blocks.append({"type": "divider"})

    single_gpu, multi_gpu = get_nim_gpu_suggestions(
        model_config, nim.certified_profiles, utilization
    )

    # Single GPU options
    if model_config:
        min_mem, rec_mem = get_memory_requirements(model_config)
        gpu_opts_text = f":bar_chart: *Single GPU Options* (min: {min_mem} GiB, rec: {rec_mem} GiB)"
        blocks.append({
            "type": "section",
            "text": {"type": "mrkdwn", "text": gpu_opts_text},
        })
    else:
        blocks.append({
            "type": "section",
            "text": {"type": "mrkdwn", "text": ":bar_chart: *Single GPU Options*"},
        })

    # Format single GPU table
    gpu_lines = []
    for s in single_gpu:
        if s.status == "insufficient":
            status = ":x:"
            ctx = "insufficient"
        elif s.status == "tight":
            status = ":warning:"
            ctx = f"{s.max_context:,} tok" if s.max_context else "tight fit"
        elif s.status == "unknown":
            status = ":grey_question:"
            ctx = "?"
        else:
            status = ":white_check_mark:"
            ctx = f"{s.max_context:,} tok" if s.max_context else "OK"

        cert_info = ""
        if s.is_certified:
            profile_info = s.certified_profile.lower() if s.certified_profile else "throughput"
            cert_info = f"  :sparkles: {s.certified_precision} {profile_info}"

        gpu_lines.append(f"{status} `{s.gpu_type:<12}` {s.memory_gib:>3} GiB → {ctx}{cert_info}")

    blocks.append({
        "type": "section",
        "text": {"type": "mrkdwn", "text": "\n".join(gpu_lines)},
    })

    # Multi-GPU options
    if multi_gpu:
        blocks.append({
            "type": "section",
            "text": {"type": "mrkdwn", "text": ":rocket: *Multi-GPU Options*"},
        })

        multi_lines = []

        # Show all configs sorted by max context (already sorted from get_nim_gpu_suggestions)
        for s in multi_gpu[:10]:
            ctx = f"{s.max_context:,} tok" if s.max_context else "?"
            if s.is_certified:
                profile_info = s.certified_profile.lower() if s.certified_profile else "throughput"
                cert_info = f"  :sparkles: {s.certified_precision} {profile_info}"
            else:
                cert_info = ""

            multi_lines.append(
                f":white_check_mark: `{s.gpu_count}x {s.gpu_type:<8}` "
                f"{s.memory_gib:>3} GiB → {ctx}{cert_info}"
            )

        if multi_lines:
            blocks.append({
                "type": "section",
                "text": {"type": "mrkdwn", "text": "\n".join(multi_lines)},
            })

    # Open-source HuggingFace version
    if nim.hf_model_id:
        blocks.append({"type": "divider"})
        hf_text = (
            f":hugging_face: *Open-Source Version:* `{nim.hf_model_id}`\n"
            f"_Run `/kv-atlas {nim.hf_model_id}` for vLLM config_"
        )
        blocks.append({
            "type": "section",
            "text": {"type": "mrkdwn", "text": hf_text},
        })

    # Similar NIMs
    from ..core.nim_catalog import get_similar_nims
    similar_nims = get_similar_nims(nim)
    if similar_nims:
        similar_list = " · ".join([
            f"`{s.nim_id.split('/')[-1]}` ({s.params_b}B)" for s in similar_nims[:4]
        ])
        blocks.append({
            "type": "context",
            "elements": [{"type": "mrkdwn", "text": f":sparkles: *Similar NIMs:* {similar_list}"}],
        })

    # Footer
    footer_text = "_Requires NGC API key. Set `NGC_API_KEY` env var._"
    blocks.append({
        "type": "context",
        "elements": [{"type": "mrkdwn", "text": footer_text}],
    })

    return blocks


def format_help_blocks() -> list[dict]:
    """Format help message as Slack blocks."""
    return [
        {
            "type": "header",
            "text": {"type": "plain_text", "text": ":robot_face: KV Atlas", "emoji": True},
        },
        {
            "type": "section",
            "text": {
                "type": "mrkdwn",
                "text": (
                    "GPU memory planner for vLLM and NVIDIA NIM.\n\n"
                    "*Commands:*\n"
                    "```"
                    "/kv-atlas <model>              # GPU options\n"
                    "/kv-atlas <model> <gpu>        # Full config\n"
                    "/kv-atlas <model> <gpu> <n>    # Multi-GPU (TP=n)\n"
                    "/kv-atlas nim:<nim-id>         # NIM docker cmd"
                    "```"
                ),
            },
        },
        {
            "type": "section",
            "text": {
                "type": "mrkdwn",
                "text": (
                    "*Examples:*\n"
                    "• `/kv-atlas Qwen/Qwen3-8B`\n"
                    "• `/kv-atlas Qwen/Qwen3-8B h100`\n"
                    "• `/kv-atlas meta-llama/Llama-3.1-70B a100-80gb 4`\n"
                    "• `/kv-atlas nim:meta/llama-3.1-8b-instruct`"
                ),
            },
        },
        {
            "type": "context",
            "elements": [{
                "type": "mrkdwn",
                "text": (
                    "GPUs: `h100` `a100-80gb` `a100-40gb` `l40s` `l4` "
                    "`a10g` `v100` `rtx-4090` `rtx-3090`"
                ),
            }],
        },
    ]
