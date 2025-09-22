#!/bin/bash

set -x

k3d cluster delete ai

# If you really want to clean things out...
if [ "$1" == "--rm" ]; then
    echo "Wiping old storage..."
    rm -rf k8s/storage-dir/*
fi

k3d cluster create ai \
    --no-lb --k3s-arg --disable=traefik@server:0 \
    --volume $(pwd)/storage-dir:/tmp/storage-dir

k3d image load -c ai ghcr.io/kflynn/ai-proxy:latest

kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.3.0/standard-install.yaml
linkerd install --crds | kubectl apply -f -
linkerd install | kubectl apply -f -
linkerd viz install | kubectl apply -f -
linkerd check

kubectl create ns ollama
kubectl annotate ns ollama "linkerd.io/inject=enabled"

kubectl apply -f k8s/ollama-pv.yaml
kubectl apply -f k8s/ollama-pvc.yaml
kubectl apply -f k8s/ollama-service.yaml
kubectl apply -f k8s/ollama-deployment.yaml

kubectl rollout status -n ollama deploy

kubectl create ns ai-proxy
kubectl annotate ns ai-proxy "linkerd.io/inject=enabled"

kubectl apply -f k8s/ai-proxy.yaml

kubectl rollout status -n ai-proxy deploy

kubectl get svc -n ai-proxy
