package run

import (
	"context"

	"github.com/OXeu/shinona/internal/sandbox"
)

type ResolveAdmissionTarget func(ctx context.Context, owner, name string, hasPersonalSSH bool) (Target, error)

func (s *Service) SetAdmissionTargetResolver(resolve ResolveAdmissionTarget) {
	s.resolveAdmission = resolve
}

func (s *Service) queuedTarget(ctx context.Context, owner, session string) (string, Target, *sandbox.Policy, error) {
	spec := sandbox.Spec{OwnerID: owner, SessionID: session, Policy: sandbox.Shared}
	if s.stores.Admission == nil {
		project, err := s.stores.Sessions.SessionProject(ctx, owner, session)
		if err != nil {
			return "", Target{}, nil, err
		}
		spec.ProjectID = project
		_, target, err := projectTarget(ctx, s.stores.Projects, s.resolve, spec, "", false)
		return project, target, nil, err
	}
	admission, err := s.stores.Admission.TurnAdmission(ctx, owner, session)
	if err != nil {
		return "", Target{}, nil, err
	}
	resolve := s.resolve
	if s.resolveAdmission != nil {
		resolve = func(ctx context.Context, owner, name string) (Target, error) {
			return s.resolveAdmission(ctx, owner, name, admission.HasPersonalSSH)
		}
	}
	if admission.Sandbox == nil {
		target, err := resolve(ctx, owner, "")
		return admission.ProjectID, target, &admission.Policy, err
	}
	spec.ProjectID = admission.ProjectID
	_, target, err := configuredProjectTarget(ctx, resolve, spec, *admission.Sandbox)
	return admission.ProjectID, target, &admission.Policy, err
}
