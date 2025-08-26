# Random AI tools

## `llm_client.py` -- Python OpenAI client

Usage:

- Make a query:

   ```bash
   python llm_client.py [--host <host>] [--port <port>] [--model <model>] prompt
   ```

- List loaded models:

   ```bash
   python llm_client.py [--host <host>] [--port <port>] -l
   ```

- Load a new model:

   ```bash
   python llm_client.py [--host <host>] [--port <port>] --pull <model>
   ```

The default host & port assume you're running Ollama locally. For use with the
Kubernetes stuff set up by `bootstrap.sh`, you'll need to use set `--host` to
point to the Emissary service's IP address, and set `--port 80`.

## ai-proxy

A really stupid Go proxy for AI requests. It's here because I didn't feel like
wrangling the Google AI Inference Engine, but I wanted a way to inject errors
into the inference requests.

## bootstrap.sh

Sets up a k3d cluster running a bunch of stuff:

- Linkerd
- Emissary-ingress as an API gateway
- ollama
- ai-proxy

Note that `bootstrap.sh` does _not_ load any models. On my laptop, I can load
`gemma3:270m`, `tinyllama`, and `codegemma` and use them, but `codegemma` is
_very slow_. `gemma3:270m` is by far the fastest.

# Putting it all together

The whole flow, then, is:

## Bootstrap

```bash
bash bootstrap.sh
```

to initialize the world, which takes some time.

## Grab Emissary's IP

Next, grab the IP address of the Emissary service:

```bash
EMISSARY=$(kubectl get svc -n emissary -o jsonpath='{.items[0].status.loadBalancer.ingress[0].ip}')
```

## Load Models (first run or after `bash bootstrap.sh --rm`)

_The very first time you bootstrap_ (or after running `bash bootstrap.sh
--rm`), you need to load the models you want to use. This can be done with the
following commands:

```bash
python llm_client.py --host $EMISSARY --port 80 --pull gemma3:270m
python llm_client.py --host $EMISSARY --port 80 --pull tinyllama
python llm_client.py --host $EMISSARY --port 80 --pull codegemma
```

## Open Viz

Fire up the Linkerd Viz dashboard.

```bash
open http://$EMISSARY/
```

## Query!

Make some queries.

```bash
python llm_client.py --host $EMISSARY --port 80 --model gemma3:270m Say hello in five words.
```

Note that you don't need to quote the prompt -- anything after the arguments is pulled in.

