"""HuggingFace API client."""

import os

import httpx

from ..core.models import ModelConfig
from ..core.recommendations import parse_model_id


class HuggingFaceClient:
    """Client for HuggingFace Hub API."""

    BASE_URL = "https://huggingface.co"
    API_URL = "https://huggingface.co/api"

    def __init__(self, client: httpx.AsyncClient | None = None, token: str | None = None):
        self._client = client
        self._owns_client = client is None
        self._token = token or os.environ.get("HF_TOKEN") or os.environ.get("HUGGINGFACE_TOKEN")

    async def __aenter__(self):
        if self._client is None:
            self._client = httpx.AsyncClient(timeout=30.0, follow_redirects=True)
        return self

    async def __aexit__(self, *args):
        if self._owns_client and self._client:
            await self._client.aclose()

    @property
    def client(self) -> httpx.AsyncClient:
        if self._client is None:
            raise RuntimeError("Client not initialized. Use async with context.")
        return self._client

    def _headers(self) -> dict:
        """Get request headers with optional auth."""
        headers = {"User-Agent": "kv-atlas/1.0"}
        if self._token:
            headers["Authorization"] = f"Bearer {self._token}"
        return headers

    async def get_model_config(self, model_id: str) -> dict:
        """Fetch config.json for a model."""
        url = f"{self.BASE_URL}/{model_id}/raw/main/config.json"
        resp = await self.client.get(url, headers=self._headers())
        resp.raise_for_status()
        return resp.json()

    async def _fetch_hf_quant_config(self, model_id: str) -> dict:
        """Fetch hf_quant_config.json (modelopt quantization config)."""
        url = f"{self.BASE_URL}/{model_id}/raw/main/hf_quant_config.json"
        resp = await self.client.get(url, headers=self._headers())
        resp.raise_for_status()
        return resp.json()

    async def get_model_info(self, model_id: str) -> dict:
        """Fetch model info from API."""
        url = f"{self.API_URL}/models/{model_id}"
        resp = await self.client.get(url, headers=self._headers())
        resp.raise_for_status()
        return resp.json()

    async def search_models(
        self,
        filter: str | None = None,
        search: str | None = None,
        sort: str = "downloads",
        direction: str = "-1",
        limit: int = 10,
    ) -> list[dict]:
        """Search models on HuggingFace Hub."""
        params = {"sort": sort, "direction": direction, "limit": limit}
        if filter:
            params["filter"] = filter
        if search:
            params["search"] = search

        url = f"{self.API_URL}/models"
        resp = await self.client.get(url, params=params, headers=self._headers())
        resp.raise_for_status()
        return resp.json()

    async def get_quantized_versions(self, model_id: str) -> list[dict]:
        """Find quantized versions of a model."""
        # HuggingFace uses base_model:quantized filter
        return await self.search_models(filter=f"base_model:quantized:{model_id}", limit=10)

    async def get_same_family(self, model_id: str, architecture: str) -> list[dict]:
        """Find models in the same family."""
        org = model_id.split("/")[0] if "/" in model_id else ""
        search_term = f"{org}/{architecture}" if org else architecture
        return await self.search_models(search=search_term, limit=15)

    async def get_similar_size(self, params_b: float) -> list[dict]:
        """Find models of similar size (different architecture)."""
        # Search for popular models in the size range
        size_range = f"{int(params_b - 2)}B-{int(params_b + 2)}B"
        return await self.search_models(search=size_range, limit=10)

    async def fetch_model_config(self, model_id: str) -> ModelConfig:
        """Fetch and parse model configuration into ModelConfig."""
        config = await self.get_model_config(model_id)

        # Parse architecture-specific fields
        num_layers = config.get(
            "num_hidden_layers",
            config.get("n_layer", config.get("num_layers", 32)),
        )

        # KV heads: check for GQA (grouped query attention)
        num_attention_heads = config.get(
            "num_attention_heads",
            config.get("n_head", 32),
        )
        num_kv_heads = config.get(
            "num_key_value_heads",
            config.get("num_kv_heads", num_attention_heads),
        )

        # Head dimension
        hidden_size = config.get("hidden_size", config.get("n_embd", 4096))
        head_dim = config.get("head_dim", hidden_size // num_attention_heads)

        # Parameter count (estimate if not available)
        # Try to get from safetensors metadata via API
        release_date = None
        try:
            model_info = await self.get_model_info(model_id)
            safetensors = model_info.get("safetensors", {})
            total_params = safetensors.get("total", 0)
            if total_params:
                num_params_b = total_params / 1e9
            else:
                num_params_b = self._estimate_params(config)
            # Extract release date from repo creation timestamp
            created_at = model_info.get("createdAt", "")
            if created_at:
                release_date = created_at[:10]  # "2026-03-19T05:08:58.000Z" -> "2026-03-19"
        except Exception:
            num_params_b = self._estimate_params(config)

        # Quantization detection
        # Check config.json quantization_config first
        quant_config = config.get("quantization_config", {})
        quant_method = quant_config.get("quant_method", "")
        quant_algo = quant_config.get("quant_algo", "").lower()
        # Fall back to hf_quant_config.json (modelopt stores config there for some models)
        if not quant_method and not quant_algo:
            try:
                hf_quant = await self._fetch_hf_quant_config(model_id)
                quant_algo = hf_quant.get("quantization", {}).get("quant_algo", "").lower()
            except Exception:
                pass
        if quant_method in ("awq", "gptq", "mxfp4") or quant_algo in ("nvfp4",):
            bits_per_param = 4
        elif quant_method == "fp8" or config.get("torch_dtype") == "float8_e4m3fn":
            bits_per_param = 8
        elif config.get("torch_dtype", config.get("dtype")) in ("float16", "bfloat16"):
            bits_per_param = 16
        else:
            bits_per_param = 16  # Assume BF16

        # MoE detection
        num_experts = config.get(
            "num_local_experts",
            config.get("num_experts", 1),
        )

        # Architecture
        architectures = config.get("architectures", [])
        architecture = architectures[0] if architectures else None

        # Max sequence length (native context)
        max_seq_len = config.get(
            "max_position_embeddings",
            config.get("max_seq_len", config.get("n_positions", 0)),
        )

        return ModelConfig(
            model_id=model_id,
            num_layers=num_layers,
            num_kv_heads=num_kv_heads,
            head_dim=head_dim,
            num_params_b=round(num_params_b, 1),
            bits_per_param=bits_per_param,
            num_experts=num_experts,
            architecture=architecture,
            max_seq_len=max_seq_len,
            release_date=release_date,
        )

    def _estimate_params(self, config: dict) -> float:
        """Estimate parameter count from model config."""
        hidden_size = config.get("hidden_size", 4096)
        num_layers = config.get("num_hidden_layers", 32)
        vocab_size = config.get("vocab_size", 32000)
        intermediate_size = config.get("intermediate_size", hidden_size * 4)

        # Rough estimation
        embedding_params = hidden_size * vocab_size * 2  # input + output
        attention_params = num_layers * (4 * hidden_size * hidden_size)  # Q, K, V, O
        ffn_params = num_layers * (2 * hidden_size * intermediate_size)
        total = embedding_params + attention_params + ffn_params

        return total / 1e9


async def fetch_similar_models(
    client: HuggingFaceClient,
    model: ModelConfig,
) -> dict:
    """Fetch similar models for recommendations.

    Returns:
        Dict with keys: quantized, same_family, similar_size, related
    """
    _, architecture, _ = parse_model_id(model.model_id)

    # Make parallel requests
    quantized = await client.get_quantized_versions(model.model_id)
    same_family = await client.get_same_family(model.model_id, architecture)
    similar_size = await client.get_similar_size(model.num_params_b)

    # Filter out the original model from results
    original_lower = model.model_id.lower()
    same_family = [m for m in same_family if m.get("id", "").lower() != original_lower]
    similar_size = [m for m in similar_size if m.get("id", "").lower() != original_lower]

    return {
        "quantized": quantized,
        "same_family": same_family,
        "similar_size": similar_size,
        "related": [],  # Could add base model / fine-tune detection
    }
