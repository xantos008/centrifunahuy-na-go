# Cedrazeka observability

Import [dashboard.json](dashboard.json) into Grafana. Select a Prometheus 3.x data source, deployment and scrape job. Set the data source scrape interval to match the job. The dashboard resolves the `cedrazeka_` and `centrifugo_` metric names automatically.

Add the `cedrazeka_metrics: "true"` and `deployment` labels to your Cedrazeka scrape targets. Give each independent deployment a unique label and scrape each node once per job. Keep histogram schema uniform within a deployment and job so that fleet percentiles account for every node. In Prometheus 3.8 and newer, use `scrape_native_histograms: true` for jobs scraping a server configured with `prometheus.native_histograms`. For Prometheus 3.5, start the server with `--enable-feature=native-histograms`. Native histograms require a protobuf scrape. [Prometheus native histograms](https://prometheus.io/docs/specs/native_histograms/) · [Grafana Prometheus variables](https://grafana.com/docs/grafana/latest/datasources/prometheus/template-variables/)

```yaml
rule_files:
  - /etc/prometheus/rules/cedrazeka.yml

scrape_configs:
  - job_name: cedrazeka
    static_configs:
      - targets: ["cedrazeka-a:8000", "cedrazeka-b:8000"]
        labels:
          cedrazeka_metrics: "true"
          deployment: production-east
```

Install [alerts.yml](alerts.yml) at the location used in `rule_files`. The shipped warning rules use these starting thresholds.

| Alert | Condition |
| --- | --- |
| Scrape failed | A discovered target reports `up=0` for two minutes. |
| Client rate limit enforced | A deployment and job have sustained non-dry-run hits for a layer, command and namespace for five minutes. |
| Analytics events dropped | Any sustained loss for an export type for two minutes. |
| Analytics flush failing | Any sustained failed flushes for an export type for five minutes. |
| Channel-state partition lagging | The worst observed age is over 30 seconds for a partition for five minutes. |

Tune the alert thresholds for your traffic and queue processing budgets. A dry-run layer only appears in the dry-run panel. Enforced operation limit hits include commands that may still execute and register as a client error, such as unsubscribe. The flush panels count completed batch cycles, grouped by the result and, on success, the total number of attempts. Percentiles use the histogram companion families. The lag panel displays the ten highest observed partition values at each evaluation in milliseconds. It takes the maximum across nodes because multiple nodes can observe the same Redis queue.

Optional and event-driven metrics appear after a producer emits a sample. An empty panel can indicate a disabled subsystem, an event that has not occurred yet, or missing scrape data. The scrape availability panel shows the fraction of discovered targets returning samples. Inventory or service-discovery monitoring is needed to detect a target that disappears from discovery entirely.
