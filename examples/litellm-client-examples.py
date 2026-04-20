#!/usr/bin/env python3
"""
TokenPool LiteLLM Client Examples

This script demonstrates how to use the TokenPool system with LiteLLM proxy
for entitlement-based AI model access.
"""

import openai
import time
import json
import requests
from typing import List, Dict, Optional
from datetime import datetime, timedelta


class TokenPoolClient:
    """Client for interacting with TokenPool-enabled LiteLLM proxy"""

    def __init__(self, api_key: str, base_url: str = "https://api.yourcompany.com/v1"):
        """
        Initialize the client

        Args:
            api_key: Entitlement-based API key in format: entitle_{tenant}_{entitlement}_{signature}
            base_url: Base URL for the LiteLLM proxy
        """
        self.api_key = api_key
        self.base_url = base_url
        self.client = openai.OpenAI(
            api_key=api_key,
            base_url=base_url
        )

        # Parse entitlement info from API key
        self._parse_api_key()

    def _parse_api_key(self):
        """Extract entitlement information from API key"""
        parts = self.api_key.split("_")
        if len(parts) >= 4 and parts[0] == "entitle":
            self.tenant_id = parts[1]
            self.entitlement_name = parts[2]
        else:
            self.tenant_id = "unknown"
            self.entitlement_name = "unknown"

    def chat_completion(self,
                       messages: List[Dict[str, str]],
                       model: str = "qwen3-8b",
                       max_tokens: int = 100,
                       temperature: float = 0.7,
                       stream: bool = False) -> openai.types.chat.ChatCompletion:
        """
        Send a chat completion request

        Args:
            messages: List of message objects with 'role' and 'content'
            model: Model name (must match entitlement's TokenPool)
            max_tokens: Maximum tokens to generate
            temperature: Sampling temperature
            stream: Whether to stream the response

        Returns:
            Chat completion response

        Raises:
            TokenPoolError: For entitlement-specific errors
        """
        try:
            response = self.client.chat.completions.create(
                model=model,
                messages=messages,
                max_tokens=max_tokens,
                temperature=temperature,
                stream=stream
            )
            return response

        except openai.AuthenticationError as e:
            self._handle_auth_error(e)

        except openai.RateLimitError as e:
            self._handle_rate_limit_error(e)

        except Exception as e:
            raise TokenPoolError(f"Unexpected error: {e}")

    def _handle_auth_error(self, error):
        """Handle authentication errors with specific TokenPool context"""
        error_msg = str(error)

        if "entitlement_expired" in error_msg:
            raise EntitlementExpiredError(
                f"Your entitlement '{self.entitlement_name}' has expired. "
                "Please request a new allocation from your administrator."
            )
        elif "entitlement_not_active" in error_msg:
            raise EntitlementNotActiveError(
                f"Your entitlement '{self.entitlement_name}' is not currently active. "
                "Check the time window and entitlement status."
            )
        elif "model_not_entitled" in error_msg:
            raise ModelNotEntitledError(
                f"Your entitlement '{self.entitlement_name}' does not include access to this model. "
                "Check your entitlement configuration."
            )
        elif "invalid_signature" in error_msg:
            raise InvalidTokenError("API key signature is invalid. Please check your credentials.")
        else:
            raise TokenPoolError(f"Authentication failed: {error_msg}")

    def _handle_rate_limit_error(self, error):
        """Handle rate limit errors"""
        error_msg = str(error)

        if "insufficient_capacity" in error_msg:
            raise InsufficientCapacityError(
                f"TokenPool has insufficient capacity for your request. "
                f"Please try again later or contact your administrator."
            )
        else:
            raise TokenPoolError(f"Rate limit exceeded: {error_msg}")

    def get_entitlement_info(self) -> Dict:
        """Get information about the current entitlement (if available)"""
        return {
            "tenant_id": self.tenant_id,
            "entitlement_name": self.entitlement_name,
            "api_key_prefix": self.api_key[:20] + "..."
        }


# Custom exception classes for better error handling
class TokenPoolError(Exception):
    """Base exception for TokenPool-related errors"""
    pass

class EntitlementExpiredError(TokenPoolError):
    """Entitlement has expired"""
    pass

class EntitlementNotActiveError(TokenPoolError):
    """Entitlement is not in active state"""
    pass

class ModelNotEntitledError(TokenPoolError):
    """Model not included in entitlement"""
    pass

class InsufficientCapacityError(TokenPoolError):
    """Insufficient capacity in TokenPool"""
    pass

class InvalidTokenError(TokenPoolError):
    """Invalid API key or token"""
    pass


def example_basic_usage():
    """Example: Basic chat completion usage"""
    print("=== Basic Usage Example ===")

    # API key for tenant-a's qwen3-8b entitlement
    api_key = "entitle_tenant-a_tenant-a-qwen3-8b_hmac-sha256-def789ghi012"

    client = TokenPoolClient(api_key=api_key)

    print(f"Client info: {client.get_entitlement_info()}")

    messages = [
        {"role": "system", "content": "You are a helpful assistant."},
        {"role": "user", "content": "What is the capital of France?"}
    ]

    try:
        response = client.chat_completion(
            messages=messages,
            model="qwen3-8b",
            max_tokens=50,
            temperature=0.7
        )

        print(f"Response: {response.choices[0].message.content}")
        print(f"Usage: {response.usage}")

    except TokenPoolError as e:
        print(f"TokenPool Error: {e}")


def example_error_handling():
    """Example: Comprehensive error handling"""
    print("\n=== Error Handling Examples ===")

    # Test with expired entitlement key
    expired_key = "entitle_tenant-b_expired-entitlement_hmac-sha256-expired123"
    client = TokenPoolClient(api_key=expired_key)

    messages = [{"role": "user", "content": "Hello"}]

    try:
        response = client.chat_completion(messages=messages, model="qwen3-8b")

    except EntitlementExpiredError as e:
        print(f"Entitlement expired: {e}")
        print("Action: Request new entitlement from administrator")

    except ModelNotEntitledError as e:
        print(f"Model not entitled: {e}")
        print("Action: Check entitlement configuration or request access")

    except InsufficientCapacityError as e:
        print(f"Insufficient capacity: {e}")
        print("Action: Retry later or contact administrator")

    except TokenPoolError as e:
        print(f"General TokenPool error: {e}")
        print("Action: Check logs and contact support")


def example_streaming_response():
    """Example: Streaming responses"""
    print("\n=== Streaming Response Example ===")

    api_key = "entitle_tenant-a_tenant-a-qwen3-8b_hmac-sha256-def789ghi012"
    client = TokenPoolClient(api_key=api_key)

    messages = [
        {"role": "user", "content": "Write a short story about a robot learning to dance."}
    ]

    try:
        response = client.chat_completion(
            messages=messages,
            model="qwen3-8b",
            max_tokens=200,
            stream=True
        )

        print("Streaming response:")
        for chunk in response:
            if chunk.choices[0].delta.content:
                print(chunk.choices[0].delta.content, end="", flush=True)
        print()

    except TokenPoolError as e:
        print(f"Error: {e}")


def example_multi_tenant_usage():
    """Example: Multiple tenants using different entitlements"""
    print("\n=== Multi-Tenant Usage Example ===")

    # Different tenants with different entitlements
    tenants = [
        {
            "name": "tenant-a",
            "api_key": "entitle_tenant-a_tenant-a-qwen3-8b_hmac-sha256-abc123",
            "model": "qwen3-8b"
        },
        {
            "name": "tenant-b",
            "api_key": "entitle_tenant-b_tenant-b-llama2-7b_hmac-sha256-def456",
            "model": "llama2-7b"
        }
    ]

    for tenant in tenants:
        print(f"\n--- {tenant['name']} ---")
        client = TokenPoolClient(api_key=tenant['api_key'])

        messages = [
            {"role": "user", "content": f"Hello from {tenant['name']}! Introduce yourself."}
        ]

        try:
            response = client.chat_completion(
                messages=messages,
                model=tenant['model'],
                max_tokens=100
            )

            print(f"Model: {tenant['model']}")
            print(f"Response: {response.choices[0].message.content}")
            print(f"Tokens used: {response.usage.total_tokens}")

        except TokenPoolError as e:
            print(f"Error for {tenant['name']}: {e}")


def example_capacity_monitoring():
    """Example: Monitoring capacity usage patterns"""
    print("\n=== Capacity Monitoring Example ===")

    api_key = "entitle_tenant-a_tenant-a-qwen3-8b_hmac-sha256-def789ghi012"
    client = TokenPoolClient(api_key=api_key)

    # Simulate multiple requests to test capacity limits
    messages = [
        {"role": "user", "content": "Generate a list of 10 programming tips."}
    ]

    total_tokens = 0
    success_count = 0

    for i in range(5):  # Try 5 requests
        print(f"\nRequest {i+1}:")

        try:
            start_time = time.time()

            response = client.chat_completion(
                messages=messages,
                model="qwen3-8b",
                max_tokens=150
            )

            end_time = time.time()
            request_time = end_time - start_time

            tokens_used = response.usage.total_tokens
            total_tokens += tokens_used
            success_count += 1

            print(f"  Success! Tokens: {tokens_used}, Time: {request_time:.2f}s")

            # Brief pause between requests
            time.sleep(1)

        except InsufficientCapacityError as e:
            print(f"  Capacity limit reached: {e}")
            break

        except TokenPoolError as e:
            print(f"  Error: {e}")

    print(f"\nSummary:")
    print(f"  Successful requests: {success_count}")
    print(f"  Total tokens used: {total_tokens}")
    if success_count > 0:
        print(f"  Average tokens per request: {total_tokens / success_count:.1f}")


def example_key_minting():
    """Example: Minting new API keys for entitlements"""
    print("\n=== Key Minting Example ===")

    # This would typically be done by an admin service
    auth_service_url = "http://tokenpool-auth-service:8080"

    # Request a new key for an active entitlement
    mint_request = {
        "entitlement_name": "tenant-c-qwen3-8b",
        "namespace": "default"
    }

    try:
        # Note: This is a mock example - actual implementation would require authentication
        print(f"Minting key for entitlement: {mint_request['entitlement_name']}")

        # Mock response
        mock_response = {
            "api_key": "entitle_tenant-c_tenant-c-qwen3-8b_hmac-sha256-new123",
            "expires_at": "2024-12-16T18:00:00Z",
            "model": "qwen3-8b",
            "rate_limits": {
                "tokens_per_second": 300,
                "requests_per_minute": 60
            }
        }

        print(f"New API key minted:")
        print(f"  Key: {mock_response['api_key']}")
        print(f"  Expires: {mock_response['expires_at']}")
        print(f"  Model: {mock_response['model']}")
        print(f"  Rate limits: {mock_response['rate_limits']}")

        # Test the new key
        new_client = TokenPoolClient(api_key=mock_response['api_key'])
        print(f"  Client info: {new_client.get_entitlement_info()}")

    except Exception as e:
        print(f"Error minting key: {e}")


def main():
    """Run all examples"""
    print("TokenPool LiteLLM Client Examples\n")

    try:
        example_basic_usage()
        example_error_handling()
        example_streaming_response()
        example_multi_tenant_usage()
        example_capacity_monitoring()
        example_key_minting()

    except KeyboardInterrupt:
        print("\nExamples interrupted by user")
    except Exception as e:
        print(f"\nUnexpected error in examples: {e}")

    print("\n=== Examples completed ===")


if __name__ == "__main__":
    main()