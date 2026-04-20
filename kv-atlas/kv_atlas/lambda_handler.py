"""AWS Lambda handler for Slack integration."""

import asyncio
import hashlib
import hmac
import json
import os
import time
from urllib.parse import parse_qs

import boto3
import httpx

from .clients.huggingface import HuggingFaceClient
from .core.analyze import analyze_model
from .core.nim_catalog import find_nim_for_model, generate_nim_docker_command, get_nim_by_id
from .formatters.slack_blocks import (
    format_analysis_blocks,
    format_error_blocks,
    format_help_blocks,
    format_nim_blocks,
)

# Lambda client for async self-invocation
_lambda_client = None


def get_lambda_client():
    """Lazy-load Lambda client."""
    global _lambda_client
    if _lambda_client is None:
        _lambda_client = boto3.client("lambda")
    return _lambda_client


def verify_slack_request(body: bytes, headers: dict, signing_secret: str) -> bool:
    """Verify request signature from Slack."""
    timestamp = headers.get("x-slack-request-timestamp", "")

    # Check timestamp is recent (within 5 minutes)
    try:
        if abs(time.time() - int(timestamp)) > 60 * 5:
            return False
    except (ValueError, TypeError):
        return False

    # Compute expected signature
    sig_basestring = f"v0:{timestamp}:{body.decode()}"
    expected = "v0=" + hmac.new(
        signing_secret.encode(),
        sig_basestring.encode(),
        hashlib.sha256,
    ).hexdigest()

    actual = headers.get("x-slack-signature", "")
    return hmac.compare_digest(expected, actual)


async def analyze_model_async(
    model_id: str,
    gpu_type: str | None = None,
    gpu_count: int = 1,
    utilization: float = 0.9,
):
    """Analyze model configuration using shared logic."""
    async with httpx.AsyncClient(timeout=30.0, follow_redirects=True) as http_client:
        return await analyze_model(
            model_id=model_id,
            http_client=http_client,
            gpu_type=gpu_type,
            gpu_count=gpu_count,
            utilization=utilization,
            suggest_similar=bool(gpu_type),
        )


async def post_to_response_url(response_url: str, blocks: list[dict]) -> None:
    """Post response to Slack response_url."""
    async with httpx.AsyncClient(timeout=30.0) as client:
        await client.post(
            response_url,
            json={
                "blocks": blocks,
                "response_type": "in_channel",
                "replace_original": True,
            },
        )


async def handle_slash_command_async(payload: dict) -> None:
    """Handle slash command asynchronously (posts to response_url)."""
    text = payload.get("text", "").strip()
    response_url = payload.get("response_url")

    if not response_url:
        return

    # Parse command: /kv-atlas <model> [gpu_type] [gpu_count]
    parts = text.split()

    if not parts or parts[0].lower() == "help":
        blocks = format_help_blocks()
        await post_to_response_url(response_url, blocks)
        return

    model_id = parts[0]

    # Check for NIM prefix (nim:org/model)
    if model_id.lower().startswith("nim:"):
        nim_id = model_id[4:]  # Remove "nim:" prefix
        gpu_type = parts[1] if len(parts) > 1 else None
        gpu_count = 1
        if len(parts) > 2:
            try:
                gpu_count = int(parts[2])
            except ValueError:
                pass

        nim = get_nim_by_id(nim_id)
        if not nim:
            blocks = format_error_blocks(f"NIM not found: `{nim_id}`", nim_id)
            await post_to_response_url(response_url, blocks)
            return

        # Fetch HuggingFace model details if available
        model_config = None
        if nim.hf_model_id:
            try:
                print(f"Fetching HF model config for NIM: {nim.hf_model_id}")
                async with httpx.AsyncClient(timeout=30.0, follow_redirects=True) as http_client:
                    hf_client = HuggingFaceClient(http_client)
                    model_config = await hf_client.fetch_model_config(nim.hf_model_id)
                print(
                    f"Fetched HF config: {model_config.num_params_b}B, {model_config.num_layers}L"
                )
            except Exception as e:
                print(f"Failed to fetch HF model config for {nim.hf_model_id}: {e}")
                # Continue without HF details

        docker_cmd = generate_nim_docker_command(nim, gpu_count)
        blocks = format_nim_blocks(nim, docker_cmd, gpu_type, gpu_count, model_config)
        await post_to_response_url(response_url, blocks)
        return

    gpu_type = parts[1] if len(parts) > 1 else None
    gpu_count = 1
    if len(parts) > 2:
        try:
            gpu_count = int(parts[2])
        except ValueError:
            pass

    try:
        result = await analyze_model_async(
            model_id=model_id,
            gpu_type=gpu_type,
            gpu_count=gpu_count,
        )

        # Find matching NIM to suggest
        nim = find_nim_for_model(model_id)

        blocks = format_analysis_blocks(result, nim_suggestion=nim)
        await post_to_response_url(response_url, blocks)

    except httpx.HTTPStatusError as e:
        if e.response.status_code == 404:
            error = f"Model not found: `{model_id}`"
        elif e.response.status_code == 401:
            error = "HuggingFace API authentication failed. Check HF_TOKEN."
        elif e.response.status_code == 403:
            error = (
                f"Access denied to `{model_id}`. "
                "This model may be gated - accept the license at huggingface.co first."
            )
        else:
            error = f"HuggingFace API error: {e.response.status_code}"
        blocks = format_error_blocks(error, model_id)
        await post_to_response_url(response_url, blocks)

    except ValueError as e:
        blocks = format_error_blocks(str(e), model_id)
        await post_to_response_url(response_url, blocks)

    except Exception as e:
        blocks = format_error_blocks(f"Unexpected error: {e}", model_id)
        await post_to_response_url(response_url, blocks)


def invoke_self_async(payload: dict) -> None:
    """Invoke this Lambda asynchronously to process the command."""
    function_name = os.environ.get("AWS_LAMBDA_FUNCTION_NAME")
    if not function_name:
        return

    get_lambda_client().invoke(
        FunctionName=function_name,
        InvocationType="Event",  # Fire-and-forget
        Payload=json.dumps({"async_task": "slash_command", "payload": payload}),
    )


async def handle_slash_command(payload: dict) -> dict:
    """Handle Slack slash command - acknowledge immediately, process async."""
    # Invoke self asynchronously to do the actual work
    invoke_self_async(payload)

    # Return empty 200 - the response_url post with replace_original will replace the command
    return {
        "statusCode": 200,
        "body": "",
    }


async def handler_async(event: dict) -> dict:
    """Async Lambda handler."""
    # Handle async self-invocation for slash command processing
    if event.get("async_task") == "slash_command":
        await handle_slash_command_async(event.get("payload", {}))
        return {"statusCode": 200, "body": "OK"}

    # Normalize headers to lowercase
    headers = {k.lower(): v for k, v in event.get("headers", {}).items()}

    # Get body
    body = event.get("body", "")
    if event.get("isBase64Encoded"):
        import base64
        body = base64.b64decode(body).decode()
    body_bytes = body.encode() if isinstance(body, str) else body

    # Verify Slack signature
    signing_secret = os.environ.get("SLACK_SIGNING_SECRET", "")
    if signing_secret and not verify_slack_request(body_bytes, headers, signing_secret):
        return {"statusCode": 403, "body": "Invalid signature"}

    # Parse body based on content type
    content_type = headers.get("content-type", "")

    if "application/json" in content_type:
        payload = json.loads(body)
    elif "application/x-www-form-urlencoded" in content_type:
        parsed = parse_qs(body)
        payload = {k: v[0] if len(v) == 1 else v for k, v in parsed.items()}
    else:
        payload = {}

    # Handle URL verification (Slack app setup)
    if payload.get("type") == "url_verification":
        return {
            "statusCode": 200,
            "body": payload.get("challenge", ""),
            "headers": {"Content-Type": "text/plain"},
        }

    # Handle slash command
    if "command" in payload:
        return await handle_slash_command(payload)

    return {
        "statusCode": 400,
        "headers": {"Content-Type": "application/json"},
        "body": json.dumps({"text": "Unknown request type"}),
    }


def lambda_handler(event: dict, context) -> dict:
    """AWS Lambda entry point."""
    return asyncio.run(handler_async(event))
