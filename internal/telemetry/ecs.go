// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
)

const ecsMetadataMaxBytes = 2 << 20 // /task can describe every container in the task.

type ecsContainerMetadata struct {
	DockerID string `json:"DockerId"`
	Name     string `json:"Name"`
	ARN      string `json:"ContainerARN"`
}

type ecsTaskMetadata struct {
	ARN              string `json:"TaskARN"`
	Cluster          string `json:"Cluster"`
	Family           string `json:"Family"`
	Revision         string `json:"Revision"`
	AvailabilityZone string `json:"AvailabilityZone"`
	LaunchType       string `json:"LaunchType"`
}

// detectECSResource uses the fields shared by the ECS task metadata v3 and v4
// endpoints. v4 adds launch type, zone and container ARN where available.
func detectECSResource(ctx context.Context, endpoint string) (*resource.Resource, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid ECS task metadata endpoint")
	}
	containerEndpoint := strings.TrimRight(u.String(), "/")
	client := &http.Client{
		Transport: &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()

	container, err := readECSMetadata[ecsContainerMetadata](ctx, client, containerEndpoint)
	if err != nil {
		return nil, fmt.Errorf("reading ECS container metadata: %w", err)
	}
	if container.DockerID == "" || container.Name == "" {
		return nil, errors.New("ECS container metadata is missing container identity")
	}
	task, err := readECSMetadata[ecsTaskMetadata](ctx, client, containerEndpoint+"/task")
	if err != nil {
		return nil, fmt.Errorf("reading ECS task metadata: %w", err)
	}
	taskARN, err := arn.Parse(task.ARN)
	if err != nil || taskARN.Service != "ecs" || taskARN.Region == "" || taskARN.AccountID == "" ||
		!strings.HasPrefix(taskARN.Resource, "task/") {
		return nil, errors.New("ECS task metadata is missing a valid task ARN")
	}
	if task.Cluster == "" || task.Family == "" || task.Revision == "" {
		return nil, errors.New("ECS task metadata is missing cluster or task definition")
	}
	cluster := task.Cluster
	if !arn.IsARN(cluster) {
		clusterARN := taskARN
		clusterARN.Resource = "cluster/" + cluster
		cluster = clusterARN.String()
	}

	attrs := []attribute.KeyValue{
		semconv.CloudProviderAWS,
		semconv.CloudPlatformAWSECS,
		semconv.CloudRegion(taskARN.Region),
		semconv.CloudAccountID(taskARN.AccountID),
		semconv.ContainerID(container.DockerID),
		semconv.ContainerName(container.Name),
		semconv.AWSECSClusterARN(cluster),
		semconv.AWSECSTaskARN(task.ARN),
		semconv.AWSECSTaskFamily(task.Family),
		semconv.AWSECSTaskRevision(task.Revision),
	}
	if task.AvailabilityZone != "" {
		attrs = append(attrs, semconv.CloudAvailabilityZone(task.AvailabilityZone))
	}
	if task.LaunchType != "" {
		attrs = append(attrs, semconv.AWSECSLaunchtypeKey.String(strings.ToLower(task.LaunchType)))
	}
	if container.ARN != "" {
		attrs = append(attrs, semconv.CloudResourceID(container.ARN), semconv.AWSECSContainerARN(container.ARN))
	}
	return resource.NewWithAttributes(semconv.SchemaURL, attrs...), nil
}

func readECSMetadata[T ecsContainerMetadata | ecsTaskMetadata](ctx context.Context, client *http.Client, endpoint string) (T, error) {
	var metadata T
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody) // #nosec G704 -- endpoint comes from the launch environment.
	if err != nil {
		return metadata, errors.New("invalid metadata request")
	}
	resp, err := client.Do(req) // #nosec G704 -- launch environment endpoint is used directly without redirects or proxies.
	if err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return metadata, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return metadata, fmt.Errorf("metadata endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, ecsMetadataMaxBytes+1))
	if err != nil {
		return metadata, fmt.Errorf("reading metadata response: %w", err)
	}
	if len(body) > ecsMetadataMaxBytes {
		return metadata, errors.New("metadata response is too large")
	}
	if err := json.Unmarshal(body, &metadata); err != nil {
		return metadata, errors.New("invalid metadata JSON")
	}
	return metadata, nil
}
