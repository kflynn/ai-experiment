# AI on a Laptop with Ollama and Linkerd

This is a demo of running local LLMs on a laptop using
[Ollama](https://ollama.com/), with a proxy in front of it to inject errors,
and [Linkerd](https://linkerd.io/) to provide observability into the requests.

The complete setup is in `bootstrap.sh`, which creates a k3d cluster running
Linkerd, Ollama, and a couple of microservices to mediate access to Ollama:

```mermaid
graph TD;
client-->ai-ingress;
ai-ingress-->ai-app;
ai-app-->ollama;
```

`ai-ingress` takes the place of a proper API gateway. `ai-app` _mostly_ just
proxies requests to Ollama, but it has a couple of extra functions:

- It can inject errors into requests, to simulate failures.
- It can manage Ollama's models.

## No, This is Not What You'd Do in Production

The point of this demo is first, to show how you can run LLMs locally in
Kubernetes on a laptop, and second, to show how Linkerd can provide
observability into the requests. It's very much a work in progress of an
example, and many decisions are driven by the desire to make it accessible to
more people with more laptops, so it can use tiny models with Ollama and we
don't run Envoys.

On the other hand, in the real world you probably _will_ have some kind of API
gateway or inference gateway, and you _will_ see errors for which you _will_
want observability. So while this is not a production-ready setup, the
principles demonstrated here can be applied to a more robust architecture.

## Quickstart

Check out [DEMO.md](DEMO.md).

## Tools

There are a couple of tools in the `tools/` directory to help interact with the
setup.

### `tools/llamero.py` -- Python OpenAI client

`llamero.py` is a simple OpenAI-compatible client for querying Ollama and for
managing Ollama's models. (_Llamero_ is a Spanish word referring to a person
who tends llamas.)

`llamero.py` can do a few different things. (For full usage details, use
`--help` as usual.)

- Make a query:

   ```bash
   python tools/llamero.py [--server <url>] [--model <model>] prompt
   ```

   The default model is `gemma3:270m`, because it runs well on a laptop.

- List loaded models:

   ```bash
   python tools/llamero.py [--server <url>] [--model <model>] -l
   ```

- Load a new model:

   ```bash
   python tools/llamero.py [--server <url>] [--model <model>] --pull <model>
   ```

- Display error injection data:

   ```bash
   python tools/llamero.py [--server <url>] -e
   ```

- Configure error injection rates:

   ```bash
   python tools/llamero.py [--server <url>] [--model <model>] -E <status>:<percentage>
   ```

   You can specify multiple `-E` flags to set different error rates, for example:

   ```bash
   python tools/llamero.py [--server <url>] -E 500:10 -E 429:5
   ```

   sets a 10% chance of 500 errors and a 5% chance of 429 errors.

By default, `llamero.py` connects to `http://localhost:11434`, which is where
Ollama listens when installed locally. You can change this with the `--server`
flag. For use with the Kubernetes stuff set up by `bootstrap.sh`, you'll need
to use set `--server` to point to the `ai-ingress` service's IP address.

### `tools/ai-metrics.py` -- Linkerd metrics display

Usage:

```bash
python tools/ai-metrics.py
```

This will use `linkerd diagnostics proxy-metrics` to watch metrics from the
`ai-ingress` and `ai-app` workloads set up by `bootstrap.sh`. It shows the
golden metrics (request rate, success rate, and latencies) on the command line
for traffic from `ai-ingress` to `ai-app` and from `ai-app` to `ollama`.

## The Proxy

In the `proxy` directory is the code for `ai-proxy`, which is the program
underlying both the `ai-ingress` and `ai-app` workloads. It's a very simple Go
web server that mostly just proxies requests to Ollama, but also has the
ability to inject errors into requests, and to manage Ollama's models.

`ai-proxy` expects to see one of two enviroment variables when it boots:

- `OLLAMA_URL` gives the URL to the Ollama server for normal use, or
- `PROXY_URL` gives the URL to another `ai-proxy`, for running in "ingress"
  mode.

If neither is set, `ai-proxy` will act as if `OLLAMA_URL` is set to
`http://ollama.ollama`. This is where the Ollama server is running in the k3d
 cluster set up by `bootstrap.sh`.

In normal usage, `ai-proxy` does a fair amount of processing to handle the
various kinds of requests that `llamero.py` might send it. In "ingress" mode
(when `PROXY_URL` is set), it just forwards everything except readiness and
liveness checks directly to `PROXY_URL`.

## bootstrap.sh

`bootstrap.sh` sets up a k3d cluster running a bunch of stuff:

- Linkerd
- In the `ollama` namespace:
   - `ollama`, which runs Ollama models
- In the `ai-app` namespace:
   - `ai-app`, talking to the `ollama` service
   - `ai-ingress`, acting as an ingress controller for access to `ai-app`

The `ai-ingress` Service in the `ai-app` namespace is set up as a LoadBalancer
service; point `llamero.py` to this Service to access everything.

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

## Grab `ai-ingress`'s IP

Next, grab the IP address of the `ai-ingress` service:

```bash
AI_INGRESS=$(kubectl get svc -n ai-app ai-ingress -o jsonpath='{.items[0].status.loadBalancer.ingress[0].ip}')
```

## Load Models (first run or after `bash bootstrap.sh --rm`)

_The very first time you bootstrap_ (or after running `bash bootstrap.sh
--rm`), you need to load the models you want to use. This can be done with the
following commands:

```bash
python tools/llamero.py --server $AI_INGRESS --pull gemma3:270m
python tools/llamero.py --server $AI_INGRESS --pull tinyllama
python tools/llamero.py --server $AI_INGRESS --pull codegemma
```

## Open Viz

```bash
linkerd viz dashboard
```

## Query!

Make some queries.

```bash
python tools/llamero.py --server $AI_INGRESS Say hello in five words.
```

Note that you don't need to quote the prompt -- anything after the arguments
is pulled in.


