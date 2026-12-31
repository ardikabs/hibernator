/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"fmt"
	"net/http"
	"strings"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
)

// The runner resolves connector and Secret references in whatever namespace they name, using
// the controller's identity. Without these checks a caller could point a connector at another
// team's credentials Secret, or a plan at another team's connector, and borrow access they were
// never granted. Every write checks every reference, changed or not.

// validateConnectorSecretRefs rejects Secret references outside the connector's namespace.
// Secrets are not in the Casbin model, so no permission could allow borrowing one; an empty
// namespace means the connector's own.
func validateConnectorSecretRefs(namespace string, spec v1.ConnectorSpec) error {
	check := func(field string, ref *v1.SecretReference) error {
		if ref == nil {
			return nil
		}
		ns := trimOpt(ref.Namespace)
		if ns == "" || ns == namespace {
			return nil
		}
		return fmt.Errorf("%s.namespace %q must be in the connector's namespace %q (or empty): connectors may only reference Secrets in their own namespace", field, ns, namespace)
	}
	if cp := spec.CloudProvider; cp != nil && cp.Aws != nil && cp.Aws.Auth.Static != nil {
		if err := check("spec.cloudProvider.aws.auth.static.secretRef", &cp.Aws.Auth.Static.SecretRef); err != nil {
			return err
		}
	}
	if kc := spec.K8sCluster; kc != nil && kc.K8s != nil {
		if err := check("spec.k8sCluster.k8s.kubeconfigRef", kc.K8s.KubeconfigRef); err != nil {
			return err
		}
	}
	return nil
}

// connectorRef is a reference from one object to a connector, named by the field that holds it.
type connectorRef struct {
	field     string
	kind      v1.ConnectorKind
	namespace string
	name      string
}

// authorizeConnectorRefs writes 403 reference_forbidden and returns false when a reference into
// another namespace names a connector the caller may not read. References within ownNamespace
// (or with no namespace) need no extra check: the write permission already covers them.
// Only denials are audited here so allowed references do not double-count the enclosing write's
// allow decision.
func (s *Server) authorizeConnectorRefs(w http.ResponseWriter, r *http.Request, principal *auth.Principal, ownNamespace string, refs []connectorRef) bool {
	for _, ref := range refs {
		ns := strings.TrimSpace(ref.namespace)
		if ns == "" || ns == ownNamespace {
			continue
		}
		name := strings.TrimSpace(ref.name)
		object := ns + "/" + name
		if !s.enforcer.Enforce(principal, auth.ResourceConnectors, auth.ActionGet, object) {
			auth.RecordAuthzDecision(s.log, r, principal, auth.ResourceConnectors, auth.ActionGet, object, false)
			s.recordAPIAudit(r, principal, audit.OutcomeDenied, "connector.get", string(ref.kind), ns, name,
				fmt.Sprintf("Denied cross-namespace %s reference %s (%s)", ref.kind, object, ref.field),
				"reference_forbidden")
			writeError(w, http.StatusForbidden, "reference_forbidden",
				fmt.Sprintf("%s names %s %s in another namespace; referencing it requires permission to get connectors %s", ref.field, ref.kind, object, object), nil)
			return false
		}
	}
	return true
}

// k8sClusterConnectorRefs lists the connectors a K8SCluster spec references.
func k8sClusterConnectorRefs(spec v1.ConnectorSpec) []connectorRef {
	if spec.K8sCluster == nil || spec.K8sCluster.ProviderRef == nil {
		return nil
	}
	p := spec.K8sCluster.ProviderRef
	return []connectorRef{{
		field:     "spec.k8sCluster.providerRef",
		kind:      v1.ConnectorKindCloudProvider,
		namespace: trimOpt(p.Namespace),
		name:      p.Name,
	}}
}

// planConnectorRefs lists the connectors a plan's targets reference.
func planConnectorRefs(spec hibernatorv1alpha1.HibernatePlanSpec) []connectorRef {
	refs := make([]connectorRef, 0, len(spec.Targets))
	for i, t := range spec.Targets {
		refs = append(refs, connectorRef{
			field:     fmt.Sprintf("spec.targets[%d].connectorRef", i),
			kind:      v1.ConnectorKind(t.ConnectorRef.Kind),
			namespace: t.ConnectorRef.Namespace,
			name:      t.ConnectorRef.Name,
		})
	}
	return refs
}
