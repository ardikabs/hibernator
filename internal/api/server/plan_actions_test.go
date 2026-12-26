/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// The test env clock reads 2026-11-30T10:00:00Z.
var actionsNow = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

const planActionsPolicy = `
p, role:admin, *, *, */*, allow
p, role:team-a-rw, plans, *, team-a/*, allow
p, role:team-a-oncall, plans, get, team-a/*, allow
p, role:team-a-oncall, plans, suspend, team-a/*, allow

g, group:team-a, role:team-a-rw
g, group:team-a-oncall, role:team-a-oncall
`

// gitopsPlan is an Argo CD-managed plan: spec edits are refused (gitops_managed), actions are not.
func gitopsPlan(phase hibernatorv1alpha1.PlanPhase) *hibernatorv1alpha1.HibernatePlan {
	p := baseTestPlan("team-a", "app", phase, map[string]string{"argocd.argoproj.io/instance": "platform-apps"})
	p.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	return p
}

type actionEnv struct {
	*testEnv
	patches *[]string
}

func newActionEnv(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) actionEnv {
	t.Helper()
	var patches []string
	inner := funcs.Patch
	funcs.Patch = func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
		data, err := patch.Data(obj)
		require.NoError(t, err)
		patches = append(patches, string(data))
		if inner != nil {
			return inner(ctx, c, obj, patch, opts...)
		}
		return c.Patch(ctx, obj, patch, opts...)
	}
	env := newTestEnvWithInterceptor(t, funcs, objs...)
	require.NoError(t, env.server.enforcer.Reload(planActionsPolicy, ""))
	return actionEnv{testEnv: env, patches: &patches}
}

func (e actionEnv) run(t *testing.T, action string, body any, groups ...string) *jsonRec {
	t.Helper()
	if len(groups) == 0 {
		groups = []string{"group:team-a"}
	}
	rec := doReq(t, e.handler, http.MethodPost, "/api/v1/plans/team-a/app/actions/"+action, mintToken("github:bob", groups...), body)
	return &jsonRec{code: rec.Code, body: rec.Body.Bytes()}
}

func (e actionEnv) live(t *testing.T) hibernatorv1alpha1.HibernatePlan {
	t.Helper()
	var p hibernatorv1alpha1.HibernatePlan
	require.NoError(t, e.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "app"}, &p))
	return p
}

// assertAnnotationOnlyPatches checks that every patch sent touched metadata.annotations only.
func (e actionEnv) assertAnnotationOnlyPatches(t *testing.T) {
	t.Helper()
	require.NotEmpty(t, *e.patches)
	for _, raw := range *e.patches {
		var doc map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &doc))
		assert.Equal(t, []string{"metadata"}, keys(doc), "patch %s", raw)
		meta, _ := doc["metadata"].(map[string]any)
		assert.Equal(t, []string{"annotations"}, keys(meta), "patch %s", raw)
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

type jsonRec struct {
	code int
	body []byte
}

func (r *jsonRec) errCode(t *testing.T) string {
	t.Helper()
	var e v1.ErrorResponse
	require.NoError(t, json.Unmarshal(r.body, &e), string(r.body))
	return e.Code
}

func (r *jsonRec) result(t *testing.T) v1.PlanActionResponse {
	t.Helper()
	require.Equal(t, http.StatusOK, r.code, string(r.body))
	var res v1.PlanActionResponse
	require.NoError(t, json.Unmarshal(r.body, &res))
	return res
}

func TestPlanActionSuspendWritesAnnotationsOnlyOnGitOpsPlan(t *testing.T) {
	env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseActive))

	res := env.run(t, "suspend", v1.PlanActionRequest{DurationSeconds: ptr.To[int64](3600), Reason: ptr.To("deploy")}).result(t)

	assert.Equal(t, v1.PlanActionSuspend, res.Action)
	assert.Contains(t, res.Message, "2026-11-30T11:00:00Z")
	live := env.live(t)
	assert.False(t, live.Spec.Suspend, "annotation-only suspension never writes spec")
	assert.Equal(t, "2026-11-30T11:00:00Z", live.Annotations[wellknown.AnnotationSuspendUntil])
	assert.Equal(t, "deploy", live.Annotations[wellknown.AnnotationSuspendReason])
	assert.Equal(t, "platform-apps", live.Labels["argocd.argoproj.io/instance"])
	env.assertAnnotationOnlyPatches(t)

	require.NotNil(t, res.Plan.Controls)
	assert.True(t, res.Plan.Controls.Suspended)
	assert.False(t, res.Plan.Controls.SuspendedInSpec)
	assert.Equal(t, "deploy", ptr.Deref(res.Plan.Controls.SuspendReason, ""))
	assert.Equal(t, int64(1), env.cache.bumpCalls.Load())
}

func TestPlanActionSuspendUntilAndDefaults(t *testing.T) {
	env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseHibernated))
	until := actionsNow.Add(4 * time.Hour).In(time.FixedZone("WIB", 7*3600))

	env.run(t, "suspend", v1.PlanActionRequest{Until: &until}).result(t)

	live := env.live(t)
	assert.Equal(t, "2026-11-30T14:00:00Z", live.Annotations[wellknown.AnnotationSuspendUntil], "stored in UTC")
	assert.Equal(t, "User initiated", live.Annotations[wellknown.AnnotationSuspendReason], "CLI default reason")
}

func TestPlanActionSuspendExtendsAnnotationSuspension(t *testing.T) {
	p := gitopsPlan(hibernatorv1alpha1.PhaseSuspended)
	p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: "2026-11-30T11:00:00Z"}
	env := newActionEnv(t, interceptor.Funcs{}, p)

	env.run(t, "suspend", v1.PlanActionRequest{DurationSeconds: ptr.To[int64](7200)}).result(t)
	assert.Equal(t, "2026-11-30T12:00:00Z", env.live(t).Annotations[wellknown.AnnotationSuspendUntil])
}

func TestPlanActionSuspendValidation(t *testing.T) {
	past := actionsNow.Add(-time.Minute)
	future := actionsNow.Add(time.Hour)
	cases := []struct {
		name string
		body any
	}{
		{"no deadline", v1.PlanActionRequest{Reason: ptr.To("x")}},
		{"no body", nil},
		{"deadline in the past", v1.PlanActionRequest{Until: &past}},
		{"both until and duration", v1.PlanActionRequest{Until: &future, DurationSeconds: ptr.To[int64](60)}},
		{"non-positive duration", v1.PlanActionRequest{DurationSeconds: ptr.To[int64](0)}},
		{"field of another action", v1.PlanActionRequest{DurationSeconds: ptr.To[int64](60), Target: ptr.To(v1.OverridePhaseTargetWakeup)}},
		{"reason too long", v1.PlanActionRequest{DurationSeconds: ptr.To[int64](60), Reason: ptr.To(strings.Repeat("x", 257))}},
		{"unknown field", map[string]any{"durationSeconds": 60, "suspend": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseActive))
			rec := env.run(t, "suspend", tc.body)
			require.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
			assert.Empty(t, *env.patches)
		})
	}
}

func TestPlanActionSuspendRefusesSpecSuspendedPlan(t *testing.T) {
	p := gitopsPlan(hibernatorv1alpha1.PhaseSuspended)
	p.Spec.Suspend = true
	env := newActionEnv(t, interceptor.Funcs{}, p)

	rec := env.run(t, "suspend", v1.PlanActionRequest{DurationSeconds: ptr.To[int64](60)})
	require.Equal(t, http.StatusConflict, rec.code)
	assert.Equal(t, "suspended_in_spec", rec.errCode(t))
}

func TestPlanActionResume(t *testing.T) {
	t.Run("annotation suspension is lifted", func(t *testing.T) {
		p := gitopsPlan(hibernatorv1alpha1.PhaseSuspended)
		p.Annotations = map[string]string{
			wellknown.AnnotationSuspendUntil:     "2026-11-30T12:00:00Z",
			wellknown.AnnotationSuspendReason:    "deploy",
			wellknown.AnnotationSuspendedAtPhase: "Active",
		}
		env := newActionEnv(t, interceptor.Funcs{}, p)

		env.run(t, "resume", nil).result(t)

		live := env.live(t)
		assert.NotContains(t, live.Annotations, wellknown.AnnotationSuspendUntil)
		assert.NotContains(t, live.Annotations, wellknown.AnnotationSuspendReason)
		assert.Equal(t, "Active", live.Annotations[wellknown.AnnotationSuspendedAtPhase], "controller bookkeeping is left to the controller")
		env.assertAnnotationOnlyPatches(t)
	})

	t.Run("spec suspension is refused, not flipped", func(t *testing.T) {
		p := gitopsPlan(hibernatorv1alpha1.PhaseSuspended)
		p.Spec.Suspend = true
		p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: "2026-11-30T12:00:00Z"}
		env := newActionEnv(t, interceptor.Funcs{}, p)

		rec := env.run(t, "resume", nil)
		require.Equal(t, http.StatusConflict, rec.code)
		assert.Equal(t, "suspended_in_spec", rec.errCode(t))
		assert.Contains(t, string(rec.body), "spec.suspend")
		assert.Empty(t, *env.patches)
		assert.True(t, env.live(t).Spec.Suspend)
	})

	t.Run("not suspended", func(t *testing.T) {
		env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseActive))
		rec := env.run(t, "resume", nil)
		require.Equal(t, http.StatusConflict, rec.code)
		assert.Equal(t, "action_not_applicable", rec.errCode(t))
	})

	t.Run("takes no parameters", func(t *testing.T) {
		env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseSuspended))
		rec := env.run(t, "resume", v1.PlanActionRequest{Reason: ptr.To("x")})
		require.Equal(t, http.StatusBadRequest, rec.code)
	})
}

func TestPlanActionOverride(t *testing.T) {
	t.Run("activates with deadline and fresh", func(t *testing.T) {
		env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseActive))
		res := env.run(t, "override", v1.PlanActionRequest{
			Target:          ptr.To(v1.OverridePhaseTargetHibernate),
			DurationSeconds: ptr.To[int64](1800),
			Fresh:           ptr.To(true),
		}).result(t)

		live := env.live(t)
		assert.Equal(t, "true", live.Annotations[wellknown.AnnotationOverrideAction])
		assert.Equal(t, "hibernate", live.Annotations[wellknown.AnnotationOverridePhaseTarget])
		assert.Equal(t, "2026-11-30T10:30:00Z", live.Annotations[wellknown.AnnotationOverrideUntil])
		assert.Equal(t, "true", live.Annotations[wellknown.AnnotationFresh])
		env.assertAnnotationOnlyPatches(t)
		require.NotNil(t, res.Plan.Controls.Override)
		assert.Equal(t, v1.OverridePhaseTargetHibernate, res.Plan.Controls.Override.Target)
	})

	t.Run("without deadline clears a stale override-until", func(t *testing.T) {
		p := gitopsPlan(hibernatorv1alpha1.PhaseHibernated)
		p.Annotations = map[string]string{wellknown.AnnotationOverrideUntil: "2026-11-30T09:00:00Z"}
		env := newActionEnv(t, interceptor.Funcs{}, p)
		env.run(t, "override", v1.PlanActionRequest{Target: ptr.To(v1.OverridePhaseTargetWakeup)}).result(t)
		live := env.live(t)
		assert.Equal(t, "wakeup", live.Annotations[wellknown.AnnotationOverridePhaseTarget])
		assert.NotContains(t, live.Annotations, wellknown.AnnotationOverrideUntil)
	})

	t.Run("target is required", func(t *testing.T) {
		env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseActive))
		require.Equal(t, http.StatusBadRequest, env.run(t, "override", v1.PlanActionRequest{}).code)
		require.Equal(t, http.StatusBadRequest, env.run(t, "override", map[string]any{"target": "sideways"}).code)
	})

	t.Run("only Active or Hibernated", func(t *testing.T) {
		env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseHibernating))
		rec := env.run(t, "override", v1.PlanActionRequest{Target: ptr.To(v1.OverridePhaseTargetWakeup)})
		require.Equal(t, http.StatusConflict, rec.code)
		assert.Equal(t, "action_not_applicable", rec.errCode(t))
		assert.Contains(t, string(rec.body), "Hibernating")
	})

	t.Run("webhook rejection is a 400", func(t *testing.T) {
		p := gitopsPlan(hibernatorv1alpha1.PhaseActive)
		env := newActionEnv(t, interceptor.Funcs{
			Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
				return planWebhookDenial("cannot set multiple control annotations simultaneously")
			},
		}, p)
		rec := env.run(t, "override", v1.PlanActionRequest{Target: ptr.To(v1.OverridePhaseTargetWakeup)})
		require.Equal(t, http.StatusBadRequest, rec.code)
		assert.Equal(t, "validation_failed", rec.errCode(t))
		assert.Contains(t, string(rec.body), "multiple control annotations")
	})
}

func TestPlanActionCancelOverride(t *testing.T) {
	p := gitopsPlan(hibernatorv1alpha1.PhaseHibernated)
	p.Annotations = map[string]string{
		wellknown.AnnotationOverrideAction:      "true",
		wellknown.AnnotationOverridePhaseTarget: "hibernate",
		wellknown.AnnotationOverrideUntil:       "2026-11-30T12:00:00Z",
	}
	env := newActionEnv(t, interceptor.Funcs{}, p)

	env.run(t, "cancel-override", nil).result(t)
	live := env.live(t)
	assert.NotContains(t, live.Annotations, wellknown.AnnotationOverrideAction)
	assert.NotContains(t, live.Annotations, wellknown.AnnotationOverridePhaseTarget)
	assert.NotContains(t, live.Annotations, wellknown.AnnotationOverrideUntil)
	env.assertAnnotationOnlyPatches(t)

	rec := env.run(t, "cancel-override", nil)
	require.Equal(t, http.StatusConflict, rec.code)
	assert.Equal(t, "action_not_applicable", rec.errCode(t))
}

func TestPlanActionRestart(t *testing.T) {
	t.Run("sets restart and fresh", func(t *testing.T) {
		env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseHibernated))
		res := env.run(t, "restart", v1.PlanActionRequest{Fresh: ptr.To(true)}).result(t)
		live := env.live(t)
		assert.Equal(t, "true", live.Annotations[wellknown.AnnotationRestart])
		assert.Equal(t, "true", live.Annotations[wellknown.AnnotationFresh])
		assert.Contains(t, res.Message, "shutdown")
		env.assertAnnotationOnlyPatches(t)
	})

	t.Run("needs a recorded operation", func(t *testing.T) {
		p := gitopsPlan(hibernatorv1alpha1.PhaseActive)
		p.Status.CurrentOperation = ""
		env := newActionEnv(t, interceptor.Funcs{}, p)
		rec := env.run(t, "restart", nil)
		require.Equal(t, http.StatusConflict, rec.code)
		assert.Contains(t, string(rec.body), "currentOperation")
	})

	t.Run("only Active or Hibernated", func(t *testing.T) {
		env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseError))
		require.Equal(t, http.StatusConflict, env.run(t, "restart", nil).code)
	})
}

func TestPlanActionRetryAndRevert(t *testing.T) {
	for _, tc := range []struct {
		action, annotation string
	}{
		{"retry", wellknown.AnnotationRetryNow},
		{"revert", wellknown.AnnotationRevert},
	} {
		t.Run(tc.action+" in Error", func(t *testing.T) {
			env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseError))
			env.run(t, tc.action, nil).result(t)
			assert.Equal(t, "true", env.live(t).Annotations[tc.annotation])
			env.assertAnnotationOnlyPatches(t)
		})
		t.Run(tc.action+" outside eligible phase", func(t *testing.T) {
			env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseActive))
			rec := env.run(t, tc.action, nil)
			require.Equal(t, http.StatusConflict, rec.code)
			assert.Equal(t, "action_not_applicable", rec.errCode(t))
			assert.Contains(t, string(rec.body), "Error")
		})
	}

	t.Run("revert in Hibernating", func(t *testing.T) {
		p := gitopsPlan(hibernatorv1alpha1.PhaseHibernating)
		// actionsNow is Monday 10:00 UTC; configure an off-hours window covering 09:00–17:00
		// so InHibernationWindow is true and NextWakeUp points to 17:00 UTC.
		p.Spec.Schedule.OffHours = []hibernatorv1alpha1.OffHourWindow{{Start: "09:00", End: "17:00", DaysOfWeek: []string{"MON"}}}
		env := newActionEnv(t, interceptor.Funcs{}, p)
		res := env.run(t, "revert", nil).result(t)
		assert.Equal(t, "true", env.live(t).Annotations[wellknown.AnnotationRevert])
		assert.Contains(t, res.Message, "draining")
		require.NotNil(t, res.Plan.Controls)
		assert.True(t, ptr.Deref(res.Plan.Controls.InHibernationWindow, false))
		require.NotNil(t, res.Plan.Controls.NextWakeUp)
		env.assertAnnotationOnlyPatches(t)
	})

	t.Run("revert in annotation-only Suspended at Hibernating", func(t *testing.T) {
		p := gitopsPlan(hibernatorv1alpha1.PhaseSuspended)
		p.Annotations = map[string]string{
			wellknown.AnnotationSuspendUntil:     "2026-11-30T12:00:00Z",
			wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseHibernating),
		}
		env := newActionEnv(t, interceptor.Funcs{}, p)
		res := env.run(t, "revert", nil).result(t)
		assert.Equal(t, "true", env.live(t).Annotations[wellknown.AnnotationRevert])
		assert.Contains(t, res.Message, "suspension will be cleared")
		env.assertAnnotationOnlyPatches(t)
	})

	t.Run("revert in spec-suspended plan is refused", func(t *testing.T) {
		p := gitopsPlan(hibernatorv1alpha1.PhaseSuspended)
		p.Spec.Suspend = true
		p.Annotations = map[string]string{
			wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseHibernating),
		}
		env := newActionEnv(t, interceptor.Funcs{}, p)
		rec := env.run(t, "revert", nil)
		require.Equal(t, http.StatusConflict, rec.code)
		assert.Equal(t, "suspended_in_spec", rec.errCode(t))
		assert.Empty(t, *env.patches)
	})

	t.Run("revert in Suspended at non-Hibernating phase is refused", func(t *testing.T) {
		for _, atPhase := range []string{"", "Active", "Hibernated", "WakingUp", "Error"} {
			p := gitopsPlan(hibernatorv1alpha1.PhaseSuspended)
			p.Annotations = map[string]string{
				wellknown.AnnotationSuspendUntil: "2026-11-30T12:00:00Z",
			}
			if atPhase != "" {
				p.Annotations[wellknown.AnnotationSuspendedAtPhase] = atPhase
			}
			env := newActionEnv(t, interceptor.Funcs{}, p)
			rec := env.run(t, "revert", nil)
			require.Equal(t, http.StatusConflict, rec.code, "atPhase=%q", atPhase)
			assert.Equal(t, "action_not_applicable", rec.errCode(t))
		}
	})

	t.Run("revert in WakingUp is refused", func(t *testing.T) {
		env := newActionEnv(t, interceptor.Funcs{}, gitopsPlan(hibernatorv1alpha1.PhaseWakingUp))
		rec := env.run(t, "revert", nil)
		require.Equal(t, http.StatusConflict, rec.code)
		assert.Equal(t, "action_not_applicable", rec.errCode(t))
	})
}

func TestPlanActionAuthorization(t *testing.T) {
	p := gitopsPlan(hibernatorv1alpha1.PhaseSuspended)
	p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: "2026-11-30T12:00:00Z"}
	env := newActionEnv(t, interceptor.Funcs{}, p)

	// An on-call role granted only `plans, suspend` can suspend...
	env.run(t, "suspend", v1.PlanActionRequest{DurationSeconds: ptr.To[int64](60)}, "group:team-a-oncall").result(t)
	// ...but not resume, and certainly not edit spec.
	require.Equal(t, http.StatusForbidden, env.run(t, "resume", nil, "group:team-a-oncall").code)
	// No grant on the namespace at all.
	require.Equal(t, http.StatusForbidden, env.run(t, "suspend", v1.PlanActionRequest{DurationSeconds: ptr.To[int64](60)}, "group:nobody").code)
	// Unknown action is not routable.
	require.Equal(t, http.StatusForbidden, env.run(t, "delete", nil).code)

	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans/team-a/missing/actions/retry", mintToken("github:bob", "group:team-a"), nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestCurrentUserListsPlanActions(t *testing.T) {
	env := newActionEnv(t, interceptor.Funcs{})
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/me", mintToken("github:bob", "group:team-a-oncall"), nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var me v1.CurrentUserResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &me))
	require.Len(t, me.Permissions.Rules, 1)
	assert.Equal(t, auth.ResourcePlans, me.Permissions.Rules[0].Resource)
	assert.ElementsMatch(t, []string{"get", "suspend"}, me.Permissions.Rules[0].Actions)
}

func TestPlanControls(t *testing.T) {
	p := gitopsPlan(hibernatorv1alpha1.PhaseError)
	p.Annotations = map[string]string{
		wellknown.AnnotationSuspendUntil:        "2026-11-30T09:00:00Z", // past: not suspended
		wellknown.AnnotationOverrideAction:      "true",
		wellknown.AnnotationOverridePhaseTarget: "wakeup",
		wellknown.AnnotationRetryNow:            "true",
	}
	c := toV1PlanControls(p, actionsNow)
	assert.False(t, c.Suspended)
	assert.False(t, c.SuspendedInSpec)
	require.NotNil(t, c.SuspendUntil)
	require.NotNil(t, c.Override)
	assert.Equal(t, v1.OverridePhaseTargetWakeup, c.Override.Target)
	assert.Nil(t, c.Override.Until)
	assert.Equal(t, v1.PlanControlsPendingActionRetry, ptr.Deref(c.PendingAction, ""))

	p.Spec.Suspend = true
	p.Annotations = map[string]string{
		wellknown.AnnotationSuspendUntil:     "garbage",
		wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseHibernating),
	}
	c = toV1PlanControls(p, actionsNow)
	assert.True(t, c.Suspended)
	assert.True(t, c.SuspendedInSpec)
	assert.Nil(t, c.SuspendUntil, "unparseable deadline is not reported")
	require.NotNil(t, c.SuspendedAtPhase)
	assert.Equal(t, v1.PlanPhaseHibernating, *c.SuspendedAtPhase)
}

func TestStatusBoardAndPlanDetailCarryControls(t *testing.T) {
	// Active with a future suspend-until: the controller has not reconciled it yet, but
	// the plan is already effectively suspended.
	// GetPlan judges the deadline by the wall clock, the status board by the server clock
	// (2026-11-30); a deadline after both keeps the test independent of the date it runs.
	p := gitopsPlan(hibernatorv1alpha1.PhaseActive)
	p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)}
	env := newActionEnv(t, interceptor.Funcs{}, p)
	token := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var plan v1.HibernatePlan
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &plan))
	require.NotNil(t, plan.Controls)
	assert.True(t, plan.Controls.Suspended)
	assert.NotNil(t, plan.Controls.NextWakeUp, "the plan read offers the next wakeup as a suspension deadline")

	require.NoError(t, env.server.enforcer.Reload("p, role:admin, *, *, */*, allow\ng, group:admins, role:admin\n", ""))
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?namespace=team-a", mintToken("github:root", "group:admins"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var board v1.StatusBoardResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &board))
	require.Len(t, board.Items, 1)
	require.NotNil(t, board.Items[0].Controls)
	assert.True(t, board.Items[0].Controls.Suspended)
	assert.NotNil(t, board.Items[0].Controls.NextWakeUp, "offered even while suspended")
	assert.Equal(t, "Suspended", ptr.Deref(board.Items[0].Reason, ""), "annotation suspension reads as suspended")
}

func planWebhookDenial(msg string) error {
	return &apierrors.StatusError{ErrStatus: metav1.Status{
		Status:  metav1.StatusFailure,
		Code:    http.StatusForbidden,
		Reason:  metav1.StatusReasonForbidden,
		Message: `admission webhook "vhibernateplan.hibernator.ardikabs.com" denied the request: ` + msg,
	}}
}

func TestNextScheduledWakeUpSkipsTheHibernationBeforeIt(t *testing.T) {
	// Monday 10:00 UTC, in the active window: tonight's hibernation comes first, and the
	// wakeup after it is Tuesday 06:00.
	clk := clocktesting.NewFakeClock(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))
	plan := &hibernatorv1alpha1.HibernatePlan{}
	plan.Spec.Schedule = hibernatorv1alpha1.Schedule{
		Timezone: "UTC",
		OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}}},
	}
	got := nextScheduledWakeUp(clk, plan, nil)
	require.NotNil(t, got)
	assert.Equal(t, time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC), got.UTC())

	assert.Nil(t, nextScheduledWakeUp(clk, &hibernatorv1alpha1.HibernatePlan{}, nil), "no schedule, no wakeup")
}
