#!/usr/bin/env python3
"""
A Python program that submits command line arguments as a request to an OpenAI-compatible LLM
running on localhost port 11434.
"""

import sys
import argparse
import httpx
import json
from tqdm import tqdm
from openai import OpenAI
from urllib.parse import urlparse


def parse_server_url(server_url):
    """Parse server URL and return base URL."""
    if not server_url.startswith(('http://', 'https://')):
        server_url = 'http://' + server_url

    parsed = urlparse(server_url)
    host = parsed.hostname or 'localhost'
    port = parsed.port

    # Set default ports if not specified
    if port is None:
        if parsed.scheme == 'https':
            port = 443
        else:
            port = 80

    return f"{parsed.scheme}://{host}:{port}"


def pull_model(base_url, model_name):
    """Pull a model from the Ollama server."""
    url = f"{base_url}/api/pull"
    data = {"name": model_name}

    try:
        print(f"Pulling model '{model_name}'...")
        print(f"(URL {url}, data {data}")

        with httpx.stream('POST', url, json=data) as response:
            response.raise_for_status()

            # Initialize progress bar
            pbar = None

            # Stream the response to show progress
            for line in response.iter_lines():
                if line:
                    try:
                        data = json.loads(line)
                        if 'status' in data:
                            status = data['status']

                            # Handle different status types
                            if status == 'pulling manifest':
                                print("Pulling manifest...")
                            elif status.startswith('pulling') and 'completed' in data and 'total' in data:
                                # Initialize progress bar on first data chunk
                                if pbar is None:
                                    total_size = data['total']
                                    pbar = tqdm(
                                        total=total_size,
                                        unit='B',
                                        unit_scale=True,
                                        unit_divisor=1024,
                                        desc="Downloading"
                                    )

                                # Update progress bar
                                completed = data['completed']
                                pbar.n = completed
                                pbar.refresh()

                            elif status == 'verifying sha256 digest':
                                if pbar:
                                    pbar.close()
                                print("Verifying...")
                            elif status == 'writing manifest':
                                print("Writing manifest...")
                            elif status == 'removing any unused layers':
                                print("Cleaning up...")
                            elif status == 'success':
                                if pbar:
                                    pbar.close()
                                print("Pull completed successfully!")
                                break

                    except json.JSONDecodeError:
                        continue

            # Clean up progress bar if still open
            if pbar:
                pbar.close()

        print(f"Successfully pulled model '{model_name}'")

    except httpx.RequestError as e:
        print(f"Error pulling model: {e}", file=sys.stderr)
        sys.exit(1)


def set_error_rates(base_url, rates_dict):
    """Set error rates on the proxy server."""
    url = f"{base_url}/api/error"

    # Convert int keys to string and ensure rates are floats
    rates_payload = {str(k): float(v) for k, v in rates_dict.items()}
    data = {"rates": rates_payload}

    try:
        response = httpx.post(url, json=data)
        response.raise_for_status()

        result = response.json()
        print(f"Error rates updated successfully: {result.get('message', 'Success')}")
        return True

    except httpx.RequestError as e:
        print(f"Error setting error rates: {e}", file=sys.stderr)
        return False
    except httpx.HTTPStatusError as e:
        try:
            error_data = e.response.json()
            print(f"Error setting error rates: {error_data.get('error', str(e))}", file=sys.stderr)
        except:
            print(f"Error setting error rates: HTTP {e.response.status_code}", file=sys.stderr)
        return False


def get_error_rates(base_url):
    """Get current error rates from the proxy server."""
    url = f"{base_url}/api/error"

    try:
        response = httpx.get(url)
        response.raise_for_status()

        data = response.json()
        rates = data.get('rates', {})

        if not rates:
            print("No error rates are currently configured.")
            return

        print("Current error rates:")
        for status_str, rate in sorted(rates.items()):
            status_code = int(status_str)
            print(f"  HTTP {status_code}: {rate}%")

    except httpx.RequestError as e:
        print(f"Error getting error rates: {e}", file=sys.stderr)
        return False
    except httpx.HTTPStatusError as e:
        print(f"Error getting error rates: HTTP {e.response.status_code}", file=sys.stderr)
        return False


def clear_error_rates(base_url, status_codes=None):
    """Clear error rates on the proxy server."""
    if status_codes is None:
        # Clear all - first get current rates
        try:
            response = httpx.get(f"{base_url}/api/error")
            response.raise_for_status()
            data = response.json()
            current_rates = data.get('rates', {})
            status_codes = list(current_rates.keys())
        except Exception as e:
            print(f"Error retrieving current error rates: {e}", file=sys.stderr)
            return False

    if not status_codes:
        print("No error rates to clear.")
        return True

    # Set all specified rates to 0 to clear them
    clear_rates = {str(code): 0.0 for code in status_codes}
    return set_error_rates(base_url, clear_rates)


def list_models(base_url):
    """List available models on the server."""
    url = f"{base_url}/api/tags"

    try:
        response = httpx.get(url)
        response.raise_for_status()

        data = response.json()
        models = data.get('models', [])

        if not models:
            print("No models found on the server.")
            return

        print("Available models:")
        for model in models:
            name = model.get('name', 'Unknown')
            size = model.get('size', 0)
            modified = model.get('modified_at', 'Unknown')

            # Convert size to human readable format
            if size > 0:
                size_gb = size / (1024**3)
                size_str = f"{size_gb:.1f}GB"
            else:
                size_str = "Unknown size"

            print(f"  - {name} ({size_str}) - Modified: {modified}")

    except httpx.RequestError as e:
        print(f"Error listing models: {e}", file=sys.stderr)
        sys.exit(1)


def main():
    # Set up argument parser
    parser = argparse.ArgumentParser(
        description="Submit a request to an OpenAI-compatible LLM on localhost:11434",
        formatter_class=argparse.RawTextHelpFormatter
    )

    parser.add_argument(
        "--server",
        default="localhost:11434",
        help="Server URL or host:port for the LLM server (default: localhost:11434)"
    )

    parser.add_argument(
        "-p", "--pull",
        metavar="MODEL",
        help="Pull the specified model from the server"
    )

    parser.add_argument(
        "-l", "--list-models",
        action="store_true",
        help="List available models on the server"
    )

    parser.add_argument(
        "-e", "--error-rates",
        action="store_true",
        help="Get current error rates from the proxy server"
    )

    parser.add_argument(
        "-E", "--set-error-rates",
        action="append",
        metavar="STATUS:RATE",
        help="Set error rate for a status code (e.g., --set-error-rate 404:25)"
    )

    parser.add_argument(
        "--clear-error-rates",
        nargs="*",
        metavar="STATUS",
        help="Clear error rates for specific status codes, or all if no codes specified"
    )

    parser.add_argument(
        "prompt",
        nargs="*",
        help="The prompt to send to the LLM (if not provided, will read from stdin)"
    )

    parser.add_argument(
        "-m", "--model",
        default="gemma3:270m",
        help="Model name to use (default: gemma3:270m)"
    )

    parser.add_argument(
        "-t", "--temperature",
        type=float,
        default=0.7,
        help="Temperature for response generation (default: 0.7)"
    )

    parser.add_argument(
        "--max-tokens",
        type=int,
        default=1000,
        help="Maximum tokens in response (default: 1000)"
    )

    parser.add_argument(
        "--system",
        help="System message to include in the request"
    )

    parser.add_argument(
        "--stream",
        action="store_true",
        help="Stream the response token by token"
    )

    args = parser.parse_args()

    # Parse server URL once
    base_url = parse_server_url(args.server)

    # Handle error management commands
    if args.error_rates:
        get_error_rates(base_url)
        return

    if args.clear_error_rates is not None:
        # If --clear-error-rates was used without arguments, clear all
        if len(args.clear_error_rates) == 0:
            clear_error_rates(base_url)
        else:
            # Clear specific status codes
            clear_error_rates(base_url, args.clear_error_rates)
        return

    if args.set_error_rates:
        # Parse and set error rates
        rates_dict = {}
        for rate_spec in args.set_error_rates:
            try:
                status_str, rate_str = rate_spec.split(':', 1)
                status_code = int(status_str)
                rate = float(rate_str)

                if status_code < 100 or status_code >= 600:
                    print(f"Error: Status code {status_code} out of valid range (100-599)", file=sys.stderr)
                    sys.exit(1)

                if rate < 0 or rate > 100:
                    print(f"Error: Rate {rate} out of valid range (0-100)", file=sys.stderr)
                    sys.exit(1)

                rates_dict[status_code] = rate

            except ValueError:
                print(f"Error: Invalid format '{rate_spec}'. Use STATUS:RATE (e.g., 404:25.0)", file=sys.stderr)
                sys.exit(1)

        if rates_dict:
            if set_error_rates(base_url, rates_dict):
                print(f"Successfully set error rates: {rates_dict}")
            else:
                sys.exit(1)
        return

    # Handle model management commands
    if args.pull:
        pull_model(base_url, args.pull)
        return

    if args.list_models:
        list_models(base_url)
        return

    # Get the prompt
    if args.prompt:
        prompt = " ".join(args.prompt)
    else:
        # Read from stdin if no prompt provided
        print("Enter your prompt (Ctrl+D when finished):")
        prompt = sys.stdin.read().strip()

    if not prompt:
        print("Error: No prompt provided", file=sys.stderr)
        sys.exit(1)

    # Initialize OpenAI client for local server
    client = OpenAI(
        base_url=f"{base_url}/v1",
        api_key="not-needed",  # Local servers often don't require real API keys
        max_retries=0  # Disable automatic retries to see raw error behavior
    )

    # Prepare messages
    messages = []

    if args.system:
        messages.append({"role": "system", "content": args.system})

    messages.append({"role": "user", "content": prompt})

    try:
        # Make the request
        if args.stream:
            # Streaming response
            stream = client.chat.completions.create(
                model=args.model,
                messages=messages,
                temperature=args.temperature,
                max_tokens=args.max_tokens,
                stream=True
            )

            print("Response:")
            for chunk in stream:
                if chunk.choices[0].delta.content is not None:
                    print(chunk.choices[0].delta.content, end="", flush=True)
            print()  # New line at the end

        else:
            # Non-streaming response
            response = client.chat.completions.create(
                model=args.model,
                messages=messages,
                temperature=args.temperature,
                max_tokens=args.max_tokens
            )

            print("Response:")
            print(response.choices[0].message.content)

    except Exception as e:
        print(f"Error communicating with LLM server: {e}", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
