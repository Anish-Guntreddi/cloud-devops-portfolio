// Package deployer runs built images as containers and health-gates promotion.
//
// DockerDeployer's procedure for a deploy:
//  1. docker run -d --label deploylite.app={app} -p 0:{containerPort} the image,
//     passing env vars.
//  2. discover the mapped host port via docker inspect.
//  3. health-check http://127.0.0.1:{hostPort}/health with retries (~20s).
//  4. on healthy: return success (the caller promotes it live and stops the
//     previously live container).
//  5. on unhealthy: remove the new container and return an error WITHOUT
//     touching the previous live container (the deploy is not promoted).
//
// Every step is logged into the log bus.
package deployer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// LogSink receives deploy log lines.
type LogSink interface {
	AppendLine(ctx context.Context, buildID int64, line string)
}

// DeployResult describes a successfully started, health-passing container.
type DeployResult struct {
	ContainerID string
	HostPort    int
}

// Deployer runs an image and returns where it is reachable.
type Deployer interface {
	// Deploy starts imageTag for app, health-checks it, and returns the result.
	// buildID keys the log lines. env is injected into the container.
	Deploy(ctx context.Context, buildID int64, app, imageTag, version string, containerPort int, env map[string]string) (DeployResult, error)
	// Stop stops and removes a container by id (best effort).
	Stop(ctx context.Context, containerID string) error
}

// DockerDeployer implements Deployer via the docker CLI.
type DockerDeployer struct {
	Logs LogSink
	// DockerHost optionally overrides DOCKER_HOST.
	DockerHost string
	// HealthTimeout bounds the health-check loop (default 20s).
	HealthTimeout time.Duration
	// HealthInterval is the delay between health attempts (default 1s).
	HealthInterval time.Duration
	// HTTPClient is used for health checks (default: 2s timeout client).
	HTTPClient *http.Client
}

// NewDockerDeployer constructs a DockerDeployer with sane defaults.
func NewDockerDeployer(logs LogSink, dockerHost string) *DockerDeployer {
	return &DockerDeployer{
		Logs:           logs,
		DockerHost:     dockerHost,
		HealthTimeout:  20 * time.Second,
		HealthInterval: 1 * time.Second,
		HTTPClient:     &http.Client{Timeout: 2 * time.Second},
	}
}

func (d *DockerDeployer) log(ctx context.Context, buildID int64, format string, a ...any) {
	if d.Logs != nil {
		d.Logs.AppendLine(ctx, buildID, fmt.Sprintf(format, a...))
	}
}

func (d *DockerDeployer) cmd(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, "docker", args...)
	if d.DockerHost != "" {
		c.Env = append(c.Environ(), "DOCKER_HOST="+d.DockerHost)
	}
	return c
}

// Deploy implements Deployer.
func (d *DockerDeployer) Deploy(ctx context.Context, buildID int64, app, imageTag, version string, containerPort int, env map[string]string) (DeployResult, error) {
	d.log(ctx, buildID, "==> deploy %s (version=%s)", imageTag, version)

	// (1) run the container detached with an ephemeral host port.
	runArgs := []string{
		"run", "-d",
		"--label", "deploylite.app=" + app,
		"--label", "deploylite.version=" + version,
		"-p", fmt.Sprintf("0:%d", containerPort),
	}
	for k, v := range env {
		runArgs = append(runArgs, "-e", fmt.Sprintf("%s=%s", k, v))
	}
	runArgs = append(runArgs, imageTag)

	out, err := d.cmd(ctx, runArgs...).CombinedOutput()
	if err != nil {
		d.log(ctx, buildID, "==> docker run failed: %v: %s", err, strings.TrimSpace(string(out)))
		return DeployResult{}, fmt.Errorf("docker run: %w: %s", err, strings.TrimSpace(string(out)))
	}
	containerID := strings.TrimSpace(string(out))
	d.log(ctx, buildID, "==> started container %s", short(containerID))

	// (2) discover the mapped host port.
	hostPort, err := d.inspectHostPort(ctx, containerID, containerPort)
	if err != nil {
		d.log(ctx, buildID, "==> could not determine host port: %v; rolling back new container", err)
		_ = d.Stop(ctx, containerID)
		return DeployResult{}, err
	}
	d.log(ctx, buildID, "==> container %s reachable on 127.0.0.1:%d", short(containerID), hostPort)

	// (3) health-check with retries.
	if err := d.waitHealthy(ctx, buildID, hostPort); err != nil {
		// (5) unhealthy: remove the new container, leave previous live untouched.
		d.log(ctx, buildID, "==> health check failed: %v; removing new container, NOT promoting", err)
		_ = d.Stop(ctx, containerID)
		return DeployResult{}, fmt.Errorf("health check failed: %w", err)
	}

	d.log(ctx, buildID, "==> health check passed; container ready for promotion")
	return DeployResult{ContainerID: containerID, HostPort: hostPort}, nil
}

// inspectHostPort returns the host port mapped to containerPort/tcp.
func (d *DockerDeployer) inspectHostPort(ctx context.Context, containerID string, containerPort int) (int, error) {
	out, err := d.cmd(ctx, "inspect", containerID).Output()
	if err != nil {
		return 0, fmt.Errorf("docker inspect: %w", err)
	}
	var inspected []struct {
		NetworkSettings struct {
			Ports map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string `json:"HostPort"`
			} `json:"Ports"`
		} `json:"NetworkSettings"`
	}
	if err := json.Unmarshal(out, &inspected); err != nil {
		return 0, fmt.Errorf("parse inspect: %w", err)
	}
	if len(inspected) == 0 {
		return 0, fmt.Errorf("inspect returned no containers")
	}
	key := fmt.Sprintf("%d/tcp", containerPort)
	bindings := inspected[0].NetworkSettings.Ports[key]
	if len(bindings) == 0 {
		return 0, fmt.Errorf("no host binding for %s", key)
	}
	// Prefer an IPv4 binding if present.
	chosen := bindings[0]
	for _, b := range bindings {
		if b.HostIP == "0.0.0.0" || b.HostIP == "127.0.0.1" {
			chosen = b
			break
		}
	}
	p, err := strconv.Atoi(chosen.HostPort)
	if err != nil {
		return 0, fmt.Errorf("parse host port %q: %w", chosen.HostPort, err)
	}
	return p, nil
}

// waitHealthy polls the container's /health endpoint until it returns 200 or
// the timeout elapses.
func (d *DockerDeployer) waitHealthy(ctx context.Context, buildID int64, hostPort int) error {
	deadline := time.Now().Add(d.HealthTimeout)
	url := fmt.Sprintf("http://127.0.0.1:%d/health", hostPort)
	var lastErr error
	attempt := 0
	for time.Now().Before(deadline) {
		attempt++
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		resp, err := d.HTTPClient.Do(req)
		if err != nil {
			lastErr = err
			d.log(ctx, buildID, "    health attempt %d: %v", attempt, err)
		} else {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
			d.log(ctx, buildID, "    health attempt %d: status %d", attempt, resp.StatusCode)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.HealthInterval):
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("timeout after %s", d.HealthTimeout)
	}
	return lastErr
}

// Stop stops and removes a container (best effort, force).
func (d *DockerDeployer) Stop(ctx context.Context, containerID string) error {
	if strings.TrimSpace(containerID) == "" {
		return nil
	}
	out, err := d.cmd(ctx, "rm", "-f", containerID).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker rm -f %s: %w: %s", short(containerID), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
