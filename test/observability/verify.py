"""Check the provisioned dashboard's queries against the replayed fixture history."""
import argparse
import json
import math
from urllib.parse import urlencode
from urllib.request import Request, urlopen


def load(url, body=None):
    if body is not None:
        body = json.dumps(body).encode()
    request = Request(url, data=body, headers={"Content-Type": "application/json"})
    with urlopen(request, timeout=15) as response:
        return json.load(response)


def verify(grafana, dashboard, start, end, deployment, job):
    queries = []
    chart_titles = {}
    for panel in dashboard["panels"]:
        for target in panel.get("targets", []):
            ref_id = f"{panel['id']}{target['refId']}"
            expr = target["expr"].replace("${deployment:regex}", deployment)
            expr = expr.replace("${job:regex}", job).replace("$__rate_interval", "30s")
            queries.append({
                "refId": ref_id, "expr": expr, "range": True, "format": "time_series", "intervalMs": 2000,
                "maxDataPoints": 500, "datasource": {"type": "prometheus", "uid": "observability-fixture"},
            })
            chart_titles[ref_id] = panel["title"]

    result = load(f"{grafana}/api/ds/query", {"queries": queries, "from": str(start), "to": str(end)})
    for ref_id, title in chart_titles.items():
        data = result["results"][ref_id]
        assert not data.get("error"), (deployment, job, title, data["error"])
        series_values = [
            [value for value in column if value is not None and math.isfinite(value)]
            for frame in data.get("frames", [])
            for column in frame["data"]["values"][1:]
        ]
        values = [value for series in series_values for value in series]
        if deployment != "missing":
            assert values and max(values) > 0, (deployment, job, title, values[:5])
            if title == "Scrape availability":
                assert min(values) == 1, (deployment, job, title, values)
            if title == "Oldest queued channel-state event":
                assert any(series and min(series) == 0 < max(series) for series in series_values), (
                    deployment, job, title, series_values
                )
        elif title == "Scrape availability":
            assert values and max(values) == 0, (deployment, job, title, values[:5])
        else:
            assert not values, (deployment, job, title, values[:5])
    print(f"{deployment}/{job}: {len(queries)} dashboard queries verified")


def verify_alerts(prometheus, end):
    groups = load(f"{prometheus}/api/v1/rules")["data"]["groups"]
    rules = {
        rule["name"]: rule["query"]
        for group in groups
        if group["name"] == "cedrazeka"
        for rule in group["rules"]
    }
    active_scopes = {(deployment, job) for deployment in ("cedrazeka", "centrifugo") for job in ("classic", "native")}
    expected = {
        "CedrazekaScrapeFailed": {("missing", job) for job in ("classic", "native")},
        "CedrazekaClientRateLimitEnforced": active_scopes,
        "CedrazekaAnalyticsDroppingEvents": active_scopes,
        "CedrazekaAnalyticsFlushFailing": active_scopes,
        "CedrazekaChannelStateQueueLagging": set(),
    }
    assert rules.keys() == expected.keys(), rules.keys()
    for name, scopes in expected.items():
        query = urlencode({"query": rules[name], "time": end / 1000})
        result = load(f"{prometheus}/api/v1/query?{query}")["data"]["result"]
        labels = [series["metric"] for series in result]
        assert {(series["deployment"], series["job"]) for series in labels} == scopes, (name, labels)
        if name == "CedrazekaClientRateLimitEnforced":
            assert all(series["layer"] == "user_command" and series["command"] == "rpc" for series in labels), labels
    print("Prometheus alert expressions verified across healthy, failed, dry-run and missing fixture series")


parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("grafana", help="loopback Grafana URL")
parser.add_argument("prometheus", help="loopback Prometheus URL")
parser.add_argument("start", type=int, help="start of the replay window, Unix milliseconds")
parser.add_argument("end", type=int, help="end of the replay window, Unix milliseconds")
args = parser.parse_args()
dashboard = load(f"{args.grafana}/api/dashboards/uid/cedrazeka-observability")["dashboard"]
for deployment in ("cedrazeka", "centrifugo", "missing"):
    for job in ("classic", "native"):
        verify(args.grafana, dashboard, args.start, args.end, deployment, job)

verify_alerts(args.prometheus, args.end)
