// SPDX-License-Identifier: Apache-2.0

package ai

import (
	"context"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

// MockProvider 是不依赖外网的确定性提供者：用于默认安装、离线环境与测试。
// 它只做保守补全，且由调用方以 OriginAI + 低置信度合并，绝不会覆盖规则高置信度结果。
type MockProvider struct{}

// Name 返回固定名称，便于证据展示。
func (p *MockProvider) Name() string { return "mock" }

// Model 返回固定模型标识。
func (p *MockProvider) Model() string { return "rule-completion-v1" }

// Complete 按固定规则补全骨架中的空缺字段。
func (p *MockProvider) Complete(_ context.Context, req Request) (Response, error) {
	spec := req.Skeleton
	facts := req.Facts

	if len(spec.Ports) == 0 {
		ports := facts.ManifestPorts
		if len(ports) == 0 {
			ports = facts.ExposedPorts
		}
		if len(ports) > 0 {
			spec.Ports = make([]appspec.Port, 0, len(ports))
			for i, port := range ports {
				name := "http"
				if i > 0 {
					name = "http-" + itoa(port)
				}
				spec.Ports = append(spec.Ports, appspec.Port{Name: name, ContainerPort: port, ServicePort: port, Protocol: "TCP"})
			}
		}
	}

	if spec.Replicas <= 1 {
		spec.Replicas = 2
	}

	if spec.Probes.Readiness == nil {
		port := 8080
		if len(spec.Ports) > 0 {
			port = spec.Ports[0].ContainerPort
		}
		path := facts.HealthPath
		if path == "" {
			path = "/"
		}
		spec.Probes.Readiness = &appspec.Probe{Path: path, Port: port, InitialDelaySeconds: 5, PeriodSeconds: 10, TimeoutSeconds: 2, FailureThreshold: 3}
	}

	if !spec.Ingress.Enabled && facts.BaseDomain != "" {
		spec.Ingress = appspec.Ingress{
			Enabled:  true,
			Host:     spec.App.Name + "." + facts.BaseDomain,
			Path:     "/",
			PathType: "Prefix",
			TLS:      true,
		}
	}

	return Response{AppSpec: spec, Provider: p.Name(), Model: p.Model()}, nil
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	buf := [8]byte{}
	pos := len(buf)
	for v > 0 {
		pos--
		buf[pos] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[pos:])
}
