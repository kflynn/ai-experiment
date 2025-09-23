import sys

import re
import subprocess
import time

from collections import defaultdict

RED = "\033[31m"
GREEN = "\033[32m"
GREY = "\033[90m"
RESET = "\033[0m"

# Here are some example lines:
# request_total{direction="outbound",authority="color.faces.svc.cluster.local",target_addr="10.42.1.10:8000",target_ip="10.42.1.10",target_port="8000",tls="true",server_id="default.faces.serviceaccount.identity.linkerd.cluster.local",dst_control_plane_ns="linkerd",dst_deployment="color-west",dst_namespace="faces",dst_pod="color-west-5f98568cc-t6zt7",dst_pod_template_hash="5f98568cc",dst_service="color",dst_serviceaccount="default",dst_zone="zone-west"} 963
# outbound_http_balancer_adaptive_load_average{parent_group="core",parent_kind="Service",parent_namespace="faces",parent_name="smiley",parent_port="80",parent_section_name="",backend_group="core",backend_kind="Service",backend_namespace="faces",backend_name="smiley",backend_port="80",backend_section_name=""} 1.4595755706605527

interesting_metrics = [
    "outbound_http_route_request_statuses_total",
    # "outbound_http_route_request_duration_seconds_bucket",
    # "outbound_http_backend_response_duration_seconds_sum",
    "response_latency_ms_bucket",
]

reInterestingMetric = re.compile(r"(" + "|".join(interesting_metrics) + r"){([^}]+)} (\d+(\.\d+)?)$")


class TargetMetrics:
    def __init__(self):
        self.http_statuses = defaultdict(int)
        self.latency_buckets = defaultdict(int)
        self.total_requests = 0
        self.total_latency_requests = 0

    def add_status(self, status, count):
        self.http_statuses[status] += count
        self.total_requests += count

    def add_latency_bucket(self, le, count):
        self.latency_buckets[le] += count

    def __str__(self):
        s = ""

        for status in sorted(self.http_statuses.keys()):
            pct = ""

            if self.total_requests > 0:
                pct = " (%.1f)" % ((self.http_statuses[status] * 100) / self.total_requests)

            s += f"  {status}: {self.http_statuses[status]}{pct}\n"

        for le in sorted(self.latency_buckets.keys(), key=lambda x: float('inf') if x == '+Inf' else float(x)):
            pct = ""

            if self.total_requests > 0:
                pct = " (%.1f)" % ((self.latency_buckets[le] * 100) / self.total_requests)

            s += f"  {le}: {self.latency_buckets[le]}{pct}\n"

        return s


def parse_labels(label_str):
    labels = {}

    for item in label_str.split(','):
        if '=' in item:
            k, v = item.split('=', 1)
            labels[k.strip()] = v.strip().strip('"')

    return labels

def get_metrics(deployment, namespace, context=None):
    try:
        cmd = [ "linkerd" ]

        if context:
            cmd.extend(["--context", context])

        cmd.extend(["diagnostics", "proxy-metrics", "-n", namespace, "deploy/" + deployment])
        output = subprocess.check_output(cmd, text=True)
    except subprocess.CalledProcessError as e:
        print("Error running linkerd:", e)
        return []

    metrics = defaultdict(lambda: TargetMetrics())

    for line in output.splitlines():
        if line.startswith("#") or not line.strip():
            continue

        matches = reInterestingMetric.match(line)

        if not matches:
            continue

        metric_name, label_string, value_string, _ = matches.groups()
        metric_name = metric_name.strip()
        labels = parse_labels(label_string)
        value = float(value_string)

        # print(f"{metric_name}")
        # print(f"  {labels}")
        # print(f"  {value}")

        if metric_name == "outbound_http_route_request_statuses_total":
            dest_ns = labels.get("parent_namespace", "unknown")
            dest_name = labels.get("parent_name", "unknown")
            target = f"{dest_name}.{dest_ns}"
            target_metrics = metrics[target]

            http_status = labels.get("http_status", "unknown")

            if http_status == "":
                error = labels.get("error", "unknown")

                if error != "unknown":
                    http_status = error

            target_metrics.add_status(http_status, int(value))
        elif metric_name == "response_latency_ms_bucket":
            direction = labels.get("direction", "unknown")

            if direction != "outbound":
                continue

            dest_ns = labels.get("dst_namespace", "unknown")
            dest_name = labels.get("dst_service", "unknown")
            le = labels.get("le", "unknown")
            target = f"{dest_name}.{dest_ns}"
            target_metrics = metrics[target]

            target_metrics.add_latency_bucket(le, int(value))

    return metrics

def print_metrics(cur_time, metrics, prev_time, prev_metrics):
    time_delta = time.mktime(cur_time) - time.mktime(prev_time)

    if time_delta <= 0:
        raise ValueError("Non-positive time delta")

    summary = {}
    output_lines = []

    for workload in sorted(metrics.keys()):
        workload_metrics = metrics[workload]
        prev_workload_metrics = prev_metrics.get(workload, {})

        for target in sorted(workload_metrics.keys()):
            target_metrics = workload_metrics[target]
            prev_target_metrics = prev_workload_metrics.get(target, TargetMetrics())

            output_lines.append(f"\n{workload} -> {target}:")

            total_requests = target_metrics.total_requests
            prev_total_requests = prev_target_metrics.total_requests
            new_requests = total_requests - prev_total_requests

            # output_lines.append(f"    prev {prev_total_requests}, total {total_requests}, new {new_requests} over {time_delta:.1f}s")

            request_rate = new_requests / time_delta

            successes = target_metrics.http_statuses.get("200", 0) + target_metrics.http_statuses.get("201", 0)

            success_rate = (successes / total_requests * 100) if total_requests > 0 else 0.0

            output_lines.append(f"  %.1f req/s, %.1f%% overall success" % (request_rate, success_rate))

            summary[(workload, target)] = (request_rate, success_rate)

            for status in sorted(target_metrics.http_statuses.keys()):
                prev_count = prev_target_metrics.http_statuses.get(status, 0)
                current_count = target_metrics.http_statuses[status]
                diff = current_count - prev_count
                rate = diff / time_delta

                # pct = ((current_count * 100.0)/ total_requests) if total_requests > 0 else 0.0
                pct = ((diff * 100.0)/ new_requests) if new_requests > 0 else 0.0

                output_lines.append(f"    {status}: {pct:.1f}%, {rate:.1f}/s")

            # Latency buckets
            if total_requests > 0:
                brackets = [ 0.5, 0.75, 0.9, 0.95, 0.99 ]
                current_bracket = 0

                output_lines.append("\n  Latency:")

                for le in sorted(target_metrics.latency_buckets.keys(), key=lambda x: float('inf') if x == '+Inf' else float(x)):
                    pct = target_metrics.latency_buckets[le] / total_requests

                    if pct >= brackets[current_bracket]:
                        output_lines.append("    P%d: %d ms" % (int(brackets[current_bracket]*100), int(float(le) if le != '+Inf' else 10000)))
                        current_bracket += 1

                        if current_bracket >= len(brackets):
                            break

    ( i2a_rps, i2a_success ) = summary.get(("ai-ingress", "ai-app.ai-app"), (0, 0))
    ( a2o_rps, a2o_success ) = summary.get(("ai-app", "ollama.ollama"), (0, 0))

    i2a_color = GREEN if i2a_success >= 99.0 else RED if i2a_success < 90.0 else GREY
    a2o_color = GREEN if a2o_success >= 99.0 else RED if a2o_success < 90.0 else GREY

    print("")
    print("ingress -(   %4.1f RPS     )-> app -(   %4.1f RPS     )-> Ollama" %
          (i2a_rps, a2o_rps))
    print("ingress -( %s%5.1f%%%s success )-> app -( %s%5.1f%%%s success )-> Ollama" %
          (i2a_color, i2a_success, RESET, a2o_color, a2o_success, RESET))
    print("")
    print("-------------------------------")
    print("\n".join(output_lines))

def main():
    prev_time = None
    prev_metrics = None
    # count = 3

    # while count > 0:
    #     count -= 1

    while True:
        now = time.localtime()

        current_metrics = {
            "ai-app": get_metrics("ai-app", "ai-app"),
            "ai-ingress": get_metrics("ai-ingress", "ai-app"),
        }

        subprocess.run("clear")
        print(time.strftime("%Y-%m-%d %H:%M:%S", now))

        if prev_time is None:
            print("  Initial collection, waiting for next interval...")
        else:
            print_metrics(now, current_metrics, prev_time, prev_metrics)

        prev_metrics = current_metrics
        prev_time = now
        time.sleep(3)

if __name__ == "__main__":
    main()
