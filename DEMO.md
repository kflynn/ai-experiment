<!--
SPDX-FileCopyrightText: 2024 Buoyant Inc.
SPDX-License-Identifier: Apache-2.0
-->

# KubeCrash Fall 2025: AI on your laptop with Ollama and Linkerd

This is the documentation - and executable code! - for the KubeCrash Fall 2025
AI demo with Ollama and Linkerd. The easiest way to use this file is to
execute it with [demosh].

Things in Markdown comments are safe to ignore when reading this later. When
executing this with [demosh], things after the horizontal rule below (which is
just before a commented `@SHOW` directive) will get displayed.

[demosh]: https://github.com/BuoyantIO/demosh

**This demo assumes that you already have a properly-configured Kubernetes
cluster and that your current `kubectl` context is set to that cluster.** If
you like, running `bootstrap.sh` will set up such a k3d cluster for you.

<!-- @import demosh/check-requirements.sh -->
<!-- @start_livecast -->
---
<!-- @SHOW -->

# KubeCrash Fall 2025: AI on your laptop with Ollama and Linkerd

Welcome to the KubeCrash Fall 2025 demo of AI on your laptop with Ollama and
Linkerd! In the interests of time, we've already set everything up on a k3d
cluster -- let's take a quick look at it.

```bash
kubectl get ns
```

## Ollama

We have Ollama running in the `ollama` namespace. There are three replicas,
all sharing the same models for now.

```bash
kubectl get pods -n ollama
```

## The AI app

In the `ai-app` namespace, we have two things running, filling the role of
our application that makes inference requests:

```bash
kubectl get pods -n ai-app
```

The `ai-app` Deployment (in the `ai-app` namespace) is our application itself.
It's not very sophisticated: it mostly just accepts queries and forwards them
to Ollama, but it also has the ability to inject errors as well.

<!-- @wait -->

The `ai-ingress` Deployment, which has an associated `ai-ingress` LoadBalancer
service, fills the role of an ingress controller. It's how we access our
application. Again, in our case this is a very simple proxy: our goal for this
demo is showing how to run and observe this stuff on your laptop, not demoing
full-fledged AI routing infrastructure. (But maybe we'll do that later!)

<!-- @wait -->

## Linkerd

Finally, we have Linkerd running, and both `ai-app` and `ollama` are meshed.
We can use the Linkerd Viz dashboard to verify this.

```bash
linkerd viz dashboard
```

<!-- @show_terminal -->
<!-- @clear -->

## Using the App

So! The point here is that we can use our application, right? Let's do that.
We start by getting the IP address of the `ai-ingress` LoadBalancer service,
since that's how we'll talk to the application.

```bash
AI_INGRESS=$(kubectl get svc -n ai-app ai-ingress -o jsonpath='{.status.loadBalancer.ingress[0].ip}')
echo $AI_INGRESS
```

Now we can use `tools/llamero.py` to make requests to our application. Let's
start with a simple one:

```bash
python tools/llamero.py --server $AI_INGRESS Hello there
```

This is using the `gemma3:270m` model, which is the least slow model I have
loaded here. We can use other models too, though:

```bash
python tools/llamero.py --server $AI_INGRESS --model tinyllama Tell me a joke.
```

This is much slower, so we'll stick with `gemma3:270m` for now.

<!-- @wait_clear -->

## Observing the Application

Let's get some background load running so that we have something to observe.

```bash
while true; do python tools/llamero.py --server $AI_INGRESS --model gemma3:270m Tell me a joke.; done > /dev/null 2>&1 &
```

This will keep making requests to our application in the background. If we go
back to the Linkerd Viz dashboard, we'll be able to see golden metrics!

```bash
linkerd viz dashboard
```

<!-- @show_terminal -->

At this point, of course, all is well. But suppose things start going wrong?

```bash
python tools/llamero.py --server $AI_INGRESS -E 503:15 -E 429:10
```

This will start injecting errors into the `ai-app` Deployment. If we run some queries, we'll see some errors:

```bash
while true; do python tools/llamero.py --server $AI_INGRESS --model gemma3:270m Tell me a joke.; done
```

What's interesting is that from the client, we can't tell where the errors are
happening. But if we look back at the Linkerd Viz dashboard, we can.

```bash
linkerd viz dashboard
```

<!-- @show_terminal -->

This is the basis of what we mean by looking into the black box. We can see
where the trouble is, we can see how bad it is, and we can drill down to see
why.

<!-- @wait_clear -->

## Not Just a Dashboard

One more thing: under the hood, what's happening is that Linkerd provides
Prometheus-compatible metrics from _every proxy_ in the mesh. Linkerd Viz (and
its newer cousin the Linkerd Dashboard) use that data for their
visualizations, but of course you can set up Grafana locally, feed those
metrics to a provider like Dash0, or use them directly from other programs.

Our `ai-metrics.py` tool is an example of that last option. You might have
noticed that the Linkerd Viz dashboard doesn't cross namespaces in its
top-level views, but we can do whatever we want in our own tools:

```bash
python tools/ai-metrics.py
```

There's no magic here: `ai-metrics.py` is literally just pulling metrics from
the `ai-ingress` and `ai-app` proxies and generating a text display from it.
It would be easy to do this in Grafana or any similar tool, but it's also easy
just to write some custom Python for it!

<!-- @wait_clear -->

## Summary

So that's it! We've seen how to run Ollama and Linkerd on a laptop, how to use
them together to run a very very simple AI application, and how to observe
that application with Linkerd Viz and our own custom tools. There's a lot more
we could do and a lot more coming from Linkerd in this area: this is just a
start.

<!-- @wait -->
