// Modified by the Cedrazeka authors, 2026. See NOTICE.

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"cloud.google.com/go/compute/metadata"
	"github.com/aws/smithy-go/logging"
	"go.opentelemetry.io/contrib/detectors/aws/ec2/v2"
	"go.opentelemetry.io/contrib/detectors/gcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
)

const cloudMetadataTimeout = 10 * time.Second

// resourceDetectors returns extra resource detectors to attach to the
// telemetry resource based on the OpenTelemetry configuration.
func resourceDetectors(cfg configtypes.OpenTelemetry) ([]resource.Detector, error) {
	var detectors []resource.Detector
	for _, name := range cfg.ResourceDetectors {
		switch name {
		case "gcp":
			detectors = append(detectors, detectorFunc(detectGCP))
		case "aws":
			detectors = append(detectors, detectorFunc(detectAWS))
		default:
			return nil, fmt.Errorf("unsupported opentelemetry resource detector: %q", name)
		}
	}
	return detectors, nil
}

type detectorFunc func(context.Context) (*resource.Resource, error)

func (d detectorFunc) Detect(ctx context.Context) (*resource.Resource, error) {
	return d(ctx)
}

func detectGCP(ctx context.Context) (*resource.Resource, error) {
	return detectGCPResource(ctx, gcp.NewDetector(), gcpPlatformHint)
}

func detectGCPResource(ctx context.Context, detector resource.Detector, platformHint func() bool) (*resource.Resource, error) {
	ctx, cancel := context.WithTimeout(ctx, cloudMetadataTimeout)
	defer cancel()

	// The upstream detector uses the metadata client's own request deadlines
	// and retries instead of propagating the context. Bound the total startup
	// wait separately. The buffered result lets the detector finish after a
	// deadline without blocking when it delivers the result.
	type detection struct {
		res *resource.Resource
		err error
	}
	done := make(chan detection, 1)
	go func() {
		res, err := detector.Detect(ctx)
		done <- detection{res, err}
	}()

	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("detecting GCP resource: %w", ctx.Err())
	case result := <-done:
		if result.err != nil {
			return nil, fmt.Errorf("detecting GCP resource: %w", result.err)
		}
		res := result.res
		if res == nil {
			if platformHint() {
				return nil, errors.New("detecting GCP resource: metadata service unavailable")
			}
			return nil, nil
		}
		return res, validateGCPResource(ctx, res)
	}
}

func validateGCPResource(ctx context.Context, res *resource.Resource) error {
	attrs := res.Set()
	platform, _ := attrs.Value(semconv.CloudPlatformKey)
	if platform != semconv.CloudPlatformGCPKubernetesEngine.Value && os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		// If the cluster-location probe failed, the upstream detector may have
		// fallen back to GCE. A missing key is normal on self-managed clusters.
		_, err := metadata.GetWithContext(ctx, "instance/attributes/cluster-location")
		var missing metadata.NotDefinedError
		switch {
		case err == nil:
			return errors.New("detecting GCP resource: GKE metadata was incomplete")
		case !errors.As(err, &missing):
			return fmt.Errorf("detecting GKE cluster location: %w", err)
		}
	}
	switch platform {
	case semconv.CloudPlatformGCPComputeEngine.Value,
		semconv.CloudPlatformGCPKubernetesEngine.Value,
		semconv.CloudPlatformGCPCloudRun.Value:
		region, _ := attrs.Value(semconv.CloudRegionKey)
		zone, _ := attrs.Value(semconv.CloudAvailabilityZoneKey)
		if region.AsString() == "" && zone.AsString() == "" {
			return errors.New("detecting GCP resource: region and availability zone missing from metadata")
		}
	case attribute.Value{}:
		// If GCE's machine-type metadata is inaccessible, the detector emits
		// only the account and provider. Allow metadata that genuinely does
		// not define machine-type on platforms the detector does not yet know.
		_, err := metadata.GetWithContext(ctx, "instance/machine-type")
		var missing metadata.NotDefinedError
		if err != nil && !errors.As(err, &missing) {
			return fmt.Errorf("detecting GCE machine type: %w", err)
		}
		if err == nil || gceSystemInfo() {
			return errors.New("detecting GCP resource: GCE metadata was incomplete")
		}
	}
	return nil
}

func gcpPlatformHint() bool {
	return os.Getenv("GCE_METADATA_HOST") != "" ||
		os.Getenv("CLOUD_RUN_JOB") != "" ||
		(os.Getenv("K_CONFIGURATION") != "" && os.Getenv("K_SERVICE") != "" && os.Getenv("K_REVISION") != "") ||
		gceSystemInfo()
}

func gceSystemInfo() bool {
	name := readSystemInfo("/sys/class/dmi/id/product_name")
	return name == "Google" || name == "Google Compute Engine"
}

func detectAWS(ctx context.Context) (*resource.Resource, error) {
	ctx, cancel := context.WithTimeout(ctx, cloudMetadataTimeout)
	defer cancel()

	endpoint := os.Getenv("ECS_CONTAINER_METADATA_URI_V4")
	if endpoint == "" {
		endpoint = os.Getenv("ECS_CONTAINER_METADATA_URI")
	}
	if endpoint != "" {
		res, err := detectECSResource(ctx, endpoint)
		if err != nil {
			return nil, fmt.Errorf("detecting AWS ECS resource: %w", err)
		}
		return res, nil
	}
	if strings.HasPrefix(os.Getenv("AWS_EXECUTION_ENV"), "AWS_ECS_") {
		return nil, errors.New("detecting AWS ECS resource: task metadata endpoint is unavailable")
	}

	detector := ec2.NewResourceDetectorWithOptions(ec2.WithAWSLogger(logging.Nop{}))
	return detectEC2Resource(ctx, detector, ec2PlatformHint)
}

func detectEC2Resource(ctx context.Context, detector resource.Detector, platformHint func() bool) (*resource.Resource, error) {
	res, err := detector.Detect(ctx)
	if err != nil {
		return nil, fmt.Errorf("detecting AWS EC2 resource: %w", err)
	}
	if res.Len() == 0 {
		// The SDK detector treats every failure to read the instance identity
		// document as an off-platform result. Check independent EC2 hints so
		// blocked instance metadata also fails startup on known EC2 hosts.
		if platformHint() {
			return nil, errors.New("detecting AWS EC2 resource: instance identity document unavailable")
		}
		return nil, nil
	}
	attrs := res.Set()
	for _, key := range []attribute.Key{semconv.CloudRegionKey, semconv.CloudAvailabilityZoneKey, semconv.HostIDKey} {
		val, _ := attrs.Value(key)
		if val.AsString() == "" {
			return nil, fmt.Errorf("detecting AWS EC2 resource: metadata is missing %s", key)
		}
	}
	return res, nil
}

func ec2PlatformHint() bool {
	return os.Getenv("AWS_EC2_METADATA_SERVICE_ENDPOINT") != "" ||
		readSystemInfo("/sys/class/dmi/id/sys_vendor") == "Amazon EC2" ||
		strings.HasPrefix(readSystemInfo("/sys/class/dmi/id/board_asset_tag"), "i-") ||
		strings.HasPrefix(strings.ToLower(readSystemInfo("/sys/class/dmi/id/product_uuid")), "ec2") ||
		strings.HasPrefix(strings.ToLower(readSystemInfo("/sys/hypervisor/uuid")), "ec2")
}

func readSystemInfo(path string) string {
	data, _ := os.ReadFile(path) // #nosec G304 -- callers pass fixed DMI and hypervisor paths.
	return strings.TrimSpace(string(data))
}
