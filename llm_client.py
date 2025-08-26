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


def pull_model(host, port, model_name):
    """Pull a model from the Ollama server."""
    url = f"http://{host}:{port}/api/pull"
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


def list_models(host, port):
    """List available models on the server."""
    url = f"http://{host}:{port}/api/tags"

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
        "prompt",
        nargs="*",
        help="The prompt to send to the LLM (if not provided, will read from stdin)"
    )

    parser.add_argument(
        "--model",
        default="tinyllama",
        help="Model name to use (default: tinyllama)"
    )

    parser.add_argument(
        "--temperature",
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

    parser.add_argument(
        "--port",
        type=int,
        default=11434,
        help="Port number for the LLM server (default: 11434)"
    )

    parser.add_argument(
        "--host",
        default="localhost",
        help="Host for the LLM server (default: localhost)"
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

    args = parser.parse_args()

    # Handle model management commands
    if args.pull:
        pull_model(args.host, args.port, args.pull)
        return

    if args.list_models:
        list_models(args.host, args.port)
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
        base_url=f"http://{args.host}:{args.port}/v1",
        api_key="not-needed"  # Local servers often don't require real API keys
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
