// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package telemetry

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestGCPResourceDetector(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		metadata map[string]string
		blocked  string
		want     map[string]string
		wantErr  string
	}{
		{
			name: "Compute Engine",
			metadata: map[string]string{
				"instance/machine-type": "projects/123/machineTypes/n2-standard-2",
				"instance/zone":         "projects/123/zones/us-central1-a",
				"instance/name":         "node",
				"instance/hostname":     "node.c.fixture.internal",
			},
			want: map[string]string{
				"cloud.platform":          "gcp_compute_engine",
				"cloud.availability_zone": "us-central1-a",
				"cloud.region":            "us-central1",
				"host.id":                 "12345",
			},
		},
		{
			name: "regional Kubernetes Engine",
			env:  map[string]string{"KUBERNETES_SERVICE_HOST": "fixture-kubernetes"},
			metadata: map[string]string{
				"instance/attributes/cluster-name":     "fixture-cluster",
				"instance/attributes/cluster-location": "us-east1",
			},
			want: map[string]string{
				"cloud.platform":   "gcp_kubernetes_engine",
				"cloud.region":     "us-east1",
				"k8s.cluster.name": "fixture-cluster",
			},
		},
		{
			name: "zonal Kubernetes Engine",
			env:  map[string]string{"KUBERNETES_SERVICE_HOST": "fixture-kubernetes"},
			metadata: map[string]string{
				"instance/attributes/cluster-name":     "fixture-cluster",
				"instance/attributes/cluster-location": "us-east1-b",
			},
			want: map[string]string{
				"cloud.platform":          "gcp_kubernetes_engine",
				"cloud.availability_zone": "us-east1-b",
				"k8s.cluster.name":        "fixture-cluster",
			},
		},
		{
			name: "Cloud Run",
			env: map[string]string{
				"K_CONFIGURATION": "fixture-configuration",
				"K_SERVICE":       "fixture-service",
				"K_REVISION":      "fixture-revision",
			},
			metadata: map[string]string{
				"instance/region": "projects/123/regions/us-east1",
			},
			want: map[string]string{
				"cloud.platform": "gcp_cloud_run",
				"cloud.region":   "us-east1",
				"faas.name":      "fixture-service",
				"faas.version":   "fixture-revision",
				"faas.instance":  "12345",
			},
		},
		{
			name: "Kubernetes Engine missing cluster identity",
			env:  map[string]string{"KUBERNETES_SERVICE_HOST": "fixture-kubernetes"},
			metadata: map[string]string{
				"instance/attributes/cluster-location": "us-east1",
			},
			wantErr: "instance/attributes/cluster-name",
		},
		{
			name: "Kubernetes Engine blocked cluster location",
			env:  map[string]string{"KUBERNETES_SERVICE_HOST": "fixture-kubernetes"},
			metadata: map[string]string{
				"instance/machine-type": "projects/123/machineTypes/n2-standard-2",
				"instance/zone":         "projects/123/zones/us-central1-a",
				"instance/name":         "node",
				"instance/hostname":     "node.c.fixture.internal",
			},
			blocked: "instance/attributes/cluster-location",
			wantErr: "detecting GKE cluster location",
		},
		{
			name: "Cloud Run missing location",
			env: map[string]string{
				"K_CONFIGURATION": "fixture-configuration",
				"K_SERVICE":       "fixture-service",
				"K_REVISION":      "fixture-revision",
			},
			wantErr: "instance/region",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, name := range []string{
				"FUNCTION_TARGET", "K_CONFIGURATION", "K_SERVICE", "K_REVISION",
				"CLOUD_RUN_JOB", "CLOUD_RUN_WORKER_POOL", "CLOUD_RUN_REVISION",
				"KUBERNETES_SERVICE_HOST", "GAE_SERVICE", "GAE_ENV", "BAREMETAL_INSTANCE_ID",
			} {
				t.Setenv(name, os.Getenv(name))
				require.NoError(t, os.Unsetenv(name))
			}
			for name, value := range tt.env {
				t.Setenv(name, value)
			}

			metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Metadata-Flavor") != "Google" {
					t.Error("metadata request missing Metadata-Flavor")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Metadata-Flavor", "Google")
				key := strings.TrimPrefix(r.URL.Path, "/computeMetadata/v1/")
				if key == tt.blocked {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				switch key {
				case "project/project-id":
					_, _ = fmt.Fprint(w, "fixture-project")
				case "instance/id":
					_, _ = fmt.Fprint(w, "12345")
				default:
					if value, ok := tt.metadata[key]; ok {
						_, _ = fmt.Fprint(w, value)
					} else {
						http.NotFound(w, r)
					}
				}
			}))
			t.Cleanup(metadata.Close)
			t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(metadata.URL, "http://"))

			t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "cloud.account.id=override-project")
			res, err := resourceWithDetector(t, "gcp")
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assertResourceAttributes(t, res, tt.want)
			assertResourceAttributes(t, res, map[string]string{
				"cloud.provider":      "gcp",
				"cloud.account.id":    "override-project",
				"service.instance.id": "fixture-node",
			})
		})
	}
}

func TestAWSResourceDetector(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/config")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", t.TempDir()+"/credentials")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_EXECUTION_ENV", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "false")
	t.Setenv("AWS_EC2_METADATA_V1_DISABLED", "true")
	t.Setenv("ECS_CONTAINER_METADATA_URI", "")
	t.Setenv("ECS_CONTAINER_METADATA_URI_V4", "")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")

	t.Run("EC2", func(t *testing.T) {
		metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/latest/api/token":
				if r.Method != http.MethodPut {
					t.Errorf("unexpected token request method %s", r.Method)
				}
				w.Header().Set("X-aws-ec2-metadata-token-ttl-seconds", "300")
				_, _ = fmt.Fprint(w, "fixture-token")
			case "/latest/dynamic/instance-identity/document", "/latest/meta-data/hostname":
				if r.Header.Get("X-aws-ec2-metadata-token") != "fixture-token" {
					t.Error("metadata request missing IMDSv2 token")
				}
				if r.URL.Path == "/latest/meta-data/hostname" {
					_, _ = fmt.Fprint(w, "fixture-host")
					return
				}
				_, _ = fmt.Fprint(w, `{"instanceId":"i-fixture","instanceType":"m7g.large","imageId":"ami-fixture","region":"us-east-1","availabilityZone":"us-east-1a","accountId":"123456789012"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(metadata.Close)
		t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", metadata.URL)
		res, err := resourceWithDetector(t, "aws")
		require.NoError(t, err)
		assertResourceAttributes(t, res, map[string]string{
			"cloud.provider":          "aws",
			"cloud.platform":          "aws_ec2",
			"cloud.region":            "us-east-1",
			"cloud.availability_zone": "us-east-1a",
			"host.id":                 "i-fixture",
			"host.name":               "fixture-host",
			"host.type":               "m7g.large",
		})
	})

	t.Run("EC2 identity document unavailable", func(t *testing.T) {
		metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/latest/api/token" {
				w.Header().Set("X-aws-ec2-metadata-token-ttl-seconds", "300")
				_, _ = fmt.Fprint(w, "fixture-token")
				return
			}
			w.WriteHeader(http.StatusForbidden)
		}))
		t.Cleanup(metadata.Close)
		t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", metadata.URL)
		_, err := resourceWithDetector(t, "aws")
		require.ErrorContains(t, err, "instance identity document unavailable")
	})

	t.Run("ECS", func(t *testing.T) {
		metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v4/fixture":
				_, _ = fmt.Fprint(w, `{"ContainerARN":"arn:aws:ecs:us-east-1:123456789012:container/fixture","DockerId":"fixture","Name":"frontend"}`)
			case "/v4/fixture/task":
				_, _ = fmt.Fprint(w, `{"TaskARN":"arn:aws:ecs:us-east-1:123456789012:task/fixture","Cluster":"fixture","Family":"fixture","Revision":"2","AvailabilityZone":"us-east-1b","LaunchType":"FARGATE"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(metadata.Close)
		t.Setenv("ECS_CONTAINER_METADATA_URI_V4", metadata.URL+"/v4/fixture")
		t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "cloud.region=override-region")
		res, err := resourceWithDetector(t, "aws")
		require.NoError(t, err)
		assertResourceAttributes(t, res, map[string]string{
			"cloud.provider":          "aws",
			"cloud.platform":          "aws_ecs",
			"cloud.region":            "override-region",
			"cloud.availability_zone": "us-east-1b",
			"aws.ecs.cluster.arn":     "arn:aws:ecs:us-east-1:123456789012:cluster/fixture",
			"aws.ecs.container.arn":   "arn:aws:ecs:us-east-1:123456789012:container/fixture",
			"aws.ecs.task.arn":        "arn:aws:ecs:us-east-1:123456789012:task/fixture",
			"aws.ecs.task.family":     "fixture",
			"aws.ecs.task.revision":   "2",
			"container.id":            "fixture",
			"container.name":          "frontend",
		})
	})

	t.Run("ECS v3", func(t *testing.T) {
		metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v3/fixture":
				_, _ = fmt.Fprint(w, `{"DockerId":"fixture","Name":"frontend"}`)
			case "/v3/fixture/task":
				_, _ = fmt.Fprint(w, `{"TaskARN":"arn:aws-cn:ecs:cn-north-1:123456789012:task/fixture","Cluster":"fixture","Family":"fixture","Revision":"2"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(metadata.Close)
		t.Setenv("ECS_CONTAINER_METADATA_URI", metadata.URL+"/v3/fixture")
		res, err := resourceWithDetector(t, "aws")
		require.NoError(t, err)
		assertResourceAttributes(t, res, map[string]string{
			"cloud.platform":      "aws_ecs",
			"cloud.region":        "cn-north-1",
			"aws.ecs.cluster.arn": "arn:aws-cn:ecs:cn-north-1:123456789012:cluster/fixture",
			"aws.ecs.task.arn":    "arn:aws-cn:ecs:cn-north-1:123456789012:task/fixture",
			"container.id":        "fixture",
			"container.name":      "frontend",
		})
		_, ok := res.Set().Value(semconv.CloudAvailabilityZoneKey)
		require.False(t, ok)
	})

	for _, tt := range []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"ECS metadata unavailable", http.StatusForbidden, `{"DockerId":"fixture","Name":"frontend"}`, "HTTP 403"},
		{"ECS null metadata", http.StatusOK, "null", "missing container identity"},
		{"ECS malformed metadata", http.StatusOK, "malformed fixture body", "invalid metadata JSON"},
		{"ECS oversized metadata", http.StatusOK, strings.Repeat("x", ecsMetadataMaxBytes+1), "metadata response is too large"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprint(w, tt.body)
			}))
			t.Cleanup(metadata.Close)
			t.Setenv("ECS_CONTAINER_METADATA_URI_V4", metadata.URL+"/v4/fixture")
			_, err := resourceWithDetector(t, "aws")
			require.ErrorContains(t, err, tt.wantErr)
			require.NotContains(t, err.Error(), "malformed fixture body")
		})
	}
}

func TestCloudResourceDetectorWithoutPlatform(t *testing.T) {
	noPlatformHint := func() bool { return false }
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	ctx := context.Background()

	gcpAbsent := detectorFunc(func(ctx context.Context) (*resource.Resource, error) {
		return detectGCPResource(ctx, detectorFunc(func(context.Context) (*resource.Resource, error) {
			return nil, nil
		}), noPlatformHint)
	})
	awsAbsent := detectorFunc(func(ctx context.Context) (*resource.Resource, error) {
		return detectEC2Resource(ctx, detectorFunc(func(context.Context) (*resource.Resource, error) {
			return resource.Empty(), nil
		}), noPlatformHint)
	})
	base, err := newResource(ctx, "fixture-node")
	require.NoError(t, err)
	res, err := newResource(ctx, "fixture-node", gcpAbsent, awsAbsent)
	require.NoError(t, err)
	require.True(t, res.Equal(base))
}

func TestGCPResourceDetectorCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	release := make(chan struct{})
	defer close(release)
	detector := detectorFunc(func(context.Context) (*resource.Resource, error) {
		cancel()
		<-release
		return nil, nil
	})
	_, err := detectGCPResource(ctx, detector, func() bool { return false })
	require.ErrorIs(t, err, context.Canceled)
}

func resourceWithDetector(t *testing.T, name string) (*resource.Resource, error) {
	t.Helper()
	detectors, err := resourceDetectors(configtypes.OpenTelemetry{ResourceDetectors: []string{name}})
	require.NoError(t, err)
	require.Len(t, detectors, 1)
	return newResource(t.Context(), "fixture-node", detectors...)
}

func assertResourceAttributes(t *testing.T, res *resource.Resource, want map[string]string) {
	t.Helper()
	require.Equal(t, semconv.SchemaURL, res.SchemaURL())
	got := make(map[string]string, res.Len())
	for _, attr := range res.Attributes() {
		got[string(attr.Key)] = attr.Value.AsString()
	}
	for k, v := range want {
		require.Equal(t, v, got[k], k)
	}
}
