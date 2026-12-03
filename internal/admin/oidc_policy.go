// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/channelcel"
)

type oidcPolicy struct {
	access      *channelcel.Program
	defaultRole role
	rules       []oidcRoleRule
}

type oidcRoleRule struct {
	role    role
	program *channelcel.Program
}

func compileOIDCPolicy(cfg configtypes.AdminOIDC) (*oidcPolicy, error) {
	access, err := channelcel.CompileClaims(cfg.AccessCEL)
	if err != nil {
		return nil, fmt.Errorf("admin OIDC access CEL: %w", err)
	}
	if access == nil {
		return nil, errors.New("admin OIDC access CEL is required")
	}

	defaultRole := roleViewer
	if cfg.DefaultRole != "" {
		defaultRole = oidcRole(cfg.DefaultRole)
		if defaultRole == roleAnonymous {
			return nil, errors.New("invalid admin OIDC default role")
		}
	}
	if len(cfg.Roles) == 0 {
		defaultRole = roleAdmin
	}

	policy := &oidcPolicy{access: access, defaultRole: defaultRole, rules: make([]oidcRoleRule, 0, len(cfg.Roles))}
	for i, rule := range cfg.Roles {
		assigned := oidcRole(rule.Role)
		if assigned == roleAnonymous {
			return nil, fmt.Errorf("invalid admin OIDC role at index %d", i)
		}
		program, err := channelcel.CompileClaims(rule.CEL)
		if err != nil {
			return nil, fmt.Errorf("admin OIDC role CEL at index %d: %w", i, err)
		}
		if program == nil {
			return nil, fmt.Errorf("admin OIDC role CEL at index %d is required", i)
		}
		policy.rules = append(policy.rules, oidcRoleRule{role: assigned, program: program})
	}
	return policy, nil
}

func oidcRole(name string) role {
	switch name {
	case "admin":
		return roleAdmin
	case "viewer":
		return roleViewer
	default:
		return roleAnonymous
	}
}

func (p *oidcPolicy) role(ctx context.Context, raw json.RawMessage) role {
	if p == nil {
		return roleAnonymous
	}
	evaluation, cancel := channelcel.NewClaimsEvaluation(ctx, raw)
	defer cancel()
	if allowed, ok := evaluation.Match(p.access); !ok || !allowed {
		return roleAnonymous
	}
	assigned := roleAnonymous
	for _, rule := range p.rules {
		matched, ok := evaluation.Match(rule.program)
		if !ok {
			return roleAnonymous
		}
		if matched {
			// Admin permissions include every viewer permission.
			assigned = max(assigned, rule.role)
		}
	}
	if assigned == roleAnonymous {
		return p.defaultRole
	}
	return assigned
}
