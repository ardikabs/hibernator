"use client";

import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { AppLink } from "@/components/app-link";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type Connector,
  type ConnectorKind,
  type ConnectorSummary,
  type K8SClusterType,
  type ParsedApiError,
} from "@/lib/api/types";
import {
  buildCreateConnectorRequest,
  buildUpdateConnectorRequest,
  connectorFormFromConnector,
  emptyConnectorForm,
  validateConnectorForm,
  type AwsAuthChoice,
  type ConnectorFormErrors,
  type ConnectorFormField,
  type ConnectorFormState,
  type K8sAccessChoice,
} from "@/lib/forms/connector-form";
import { DEFAULT_NAMESPACE } from "@/lib/forms/defaults";
import { connectorHref, fetchAllConnectors } from "@/lib/views/connectors";
import { exportConnectorYaml } from "@/lib/yaml/export";
import { formatGitOpsTool, OwnershipBadge } from "@/components/ownership-badge";
import { Combobox, type ComboboxOption } from "@/components/combobox";
import {
  ConfirmWriteDialog,
  shouldSurfaceWriteErrorOnPage,
  type ConfirmWriteItem,
} from "@/components/confirm-write-dialog";

export interface ConnectorFormProps {
  mode: "create" | "edit";
  initialConnector?: Connector;
  defaultNamespace?: string;
  onSuccess: (connector: Connector) => void;
}

interface Choice<T extends string> {
  value: T;
  label: string;
}

const KIND_CHOICES: readonly Choice<ConnectorKind>[] = [
  { value: "CloudProvider", label: "Cloud provider" },
  { value: "K8SCluster", label: "Kubernetes cluster" },
];

const CLUSTER_CHOICES: readonly Choice<K8SClusterType>[] = [
  { value: "eks", label: "EKS" },
  { value: "gke", label: "GKE" },
  { value: "k8s", label: "Any Kubernetes" },
];

const AWS_AUTH_CHOICES: readonly Choice<AwsAuthChoice>[] = [
  { value: "serviceAccount", label: "IRSA" },
  { value: "static", label: "Access keys Secret" },
  { value: "both", label: "Both" },
];

const K8S_ACCESS_CHOICES: readonly Choice<K8sAccessChoice>[] = [
  { value: "kubeconfig", label: "Kubeconfig Secret" },
  { value: "inCluster", label: "In-cluster" },
];

function Segmented<T extends string>({
  legend,
  name,
  value,
  choices,
  disabled,
  onChange,
}: {
  legend: string;
  name: string;
  value: T;
  choices: readonly Choice<T>[];
  disabled?: boolean;
  onChange: (value: T) => void;
}) {
  return (
    <fieldset className="segmented" disabled={disabled}>
      <legend className="segmented__legend">{legend}</legend>
      <div className="segmented__options">
        {choices.map((choice) => (
          <label key={choice.value} className="segmented__option">
            <input
              type="radio"
              name={name}
              value={choice.value}
              checked={value === choice.value}
              onChange={() => onChange(choice.value)}
            />
            <span>{choice.label}</span>
          </label>
        ))}
      </div>
    </fieldset>
  );
}

export function ConnectorForm({ mode, initialConnector, defaultNamespace, onSuccess }: ConnectorFormProps) {
  const isEdit = mode === "edit";
  const ownership = initialConnector?.ownership;
  const isReadOnly = isEdit && ownership ? !ownership.editable : false;

  const [form, setForm] = useState<ConnectorFormState>(() =>
    initialConnector
      ? connectorFormFromConnector(initialConnector)
      : emptyConnectorForm(defaultNamespace?.trim() || DEFAULT_NAMESPACE),
  );
  const [errors, setErrors] = useState<ConnectorFormErrors>({});
  const [submitted, setSubmitted] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [pendingConfirm, setPendingConfirm] = useState(false);
  const [dialogError, setDialogError] = useState("");
  const [apiError, setApiError] = useState<ParsedApiError | null>(null);
  const errorBannerRef = useRef<HTMLDivElement>(null);
  const [cloudProviders, setCloudProviders] = useState<ConnectorSummary[]>([]);

  useEffect(() => {
    if (apiError) {
      errorBannerRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  }, [apiError]);

  // CloudProviders the caller can see, offered as providerRef suggestions. A failure only
  // loses the suggestions; the field still takes any name.
  useEffect(() => {
    const controller = new AbortController();
    void (async () => {
      try {
        const { items, error } = await fetchAllConnectors(
          createBrowserApiClient(),
          { kind: "CloudProvider" },
          controller.signal,
        );
        if (!controller.signal.aborted && !error) {
          setCloudProviders(items);
        }
      } catch {
        // Suggestions are optional.
      }
    })();
    return () => {
      controller.abort();
    };
  }, []);

  function update<K extends ConnectorFormField>(field: K, value: ConnectorFormState[K]) {
    const next = { ...form, [field]: value };
    setForm(next);
    if (submitted) {
      setErrors(validateConnectorForm(next, mode));
    }
  }

  const preview = useMemo(
    () => exportConnectorYaml(buildCreateConnectorRequest(form)),
    [form],
  );

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (isReadOnly || submitting) {
      return;
    }
    setSubmitted(true);
    setApiError(null);
    setDialogError("");
    const found = validateConnectorForm(form, mode);
    setErrors(found);
    if (Object.keys(found).length > 0) {
      return;
    }
    setPendingConfirm(true);
  }

  async function confirmWrite() {
    if (submitting) {
      return;
    }
    setSubmitting(true);
    setDialogError("");
    setApiError(null);
    try {
      const client = createBrowserApiClient();
      if (isEdit && initialConnector) {
        const { data, error, response } = await client.PUT(
          "/api/v1/connectors/{kind}/{namespace}/{name}",
          {
            params: {
              path: {
                kind: initialConnector.kind,
                namespace: initialConnector.metadata.namespace,
                name: initialConnector.metadata.name,
              },
            },
            body: buildUpdateConnectorRequest(form),
          },
        );
        if (error || !data) {
          const parsed = parseApiError(error, response.status);
          if (shouldSurfaceWriteErrorOnPage(parsed)) {
            setPendingConfirm(false);
            setApiError(parsed);
          } else {
            setDialogError(parsed.message);
          }
          return;
        }
        setPendingConfirm(false);
        onSuccess(data);
      } else {
        const { data, error, response } = await client.POST("/api/v1/connectors", {
          body: buildCreateConnectorRequest(form),
        });
        if (error || !data) {
          const parsed = parseApiError(error, response.status);
          if (shouldSurfaceWriteErrorOnPage(parsed)) {
            setPendingConfirm(false);
            setApiError(parsed);
          } else {
            setDialogError(parsed.message);
          }
          return;
        }
        setPendingConfirm(false);
        onSuccess(data);
      }
    } catch {
      setDialogError("Failed to reach the API server. Please try again.");
    } finally {
      setSubmitting(false);
    }
  }

  function textField(
    field: ConnectorFormField,
    label: string,
    options: { placeholder?: string; hint?: ReactNode; disabled?: boolean; mono?: boolean } = {},
  ) {
    const id = `connector-${field}`;
    const error = errors[field];
    const hintId = `${id}-hint`;
    return (
      <div className="field">
        <label className="field__label" htmlFor={id}>
          {label}
        </label>
        <input
          id={id}
          type="text"
          className={options.mono ? "input mono" : "input"}
          value={String(form[field] ?? "")}
          placeholder={options.placeholder}
          disabled={options.disabled}
          autoComplete="off"
          spellCheck={false}
          aria-invalid={error ? true : undefined}
          aria-describedby={error || options.hint ? hintId : undefined}
          onChange={(e) => update(field, e.target.value as never)}
        />
        {error ? (
          <span id={hintId} className="field__hint field__hint--error">
            {error}
          </span>
        ) : options.hint ? (
          <span id={hintId} className="field__hint">
            {options.hint}
          </span>
        ) : null}
      </div>
    );
  }

  const secretHint = (
    <>Name only. The console never reads or shows Secret contents; create the Secret with kubectl or your secrets tooling.</>
  );
  const secretNamespaceHint = `Must be the connector's namespace (${form.namespace.trim() || DEFAULT_NAMESPACE}); leave empty to use it.`;
  // One option per name; the description says which namespaces have it.
  const providerOptions: ComboboxOption[] = Array.from(
    cloudProviders
      .reduce((byName, cp) => byName.set(cp.name, [...(byName.get(cp.name) ?? []), cp]), new Map<string, ConnectorSummary[]>())
      .entries(),
  ).map(([name, cps]) => ({
    value: name,
    description: cps.map((cp) => `${cp.namespace}/${cp.name}${cp.ready ? "" : " (not ready)"}`).join(", "),
  }));

  const providerFields = (required: boolean) => (
    <div className="grid-2">
      <Combobox
        label={required ? "CloudProvider" : "CloudProvider (optional)"}
        value={form.providerName}
        options={providerOptions}
        onChange={(value) => update("providerName", value)}
        placeholder="aws-prod"
        disabled={isReadOnly}
        hint={
          required
            ? "The CloudProvider whose AWS credentials reach this cluster."
            : "Only if the runner needs cloud credentials for this cluster."
        }
        error={errors.providerName}
      />
      {textField("providerNamespace", "CloudProvider namespace", {
        placeholder: form.namespace.trim() || DEFAULT_NAMESPACE,
        hint: "Leave empty for the connector's namespace. Another namespace needs read access to that CloudProvider.",
      })}
    </div>
  );

  const fieldErrorCount = Object.keys(errors).length;

  function buildReviewItems(): ConfirmWriteItem[] {
    const ns = form.namespace.trim() || DEFAULT_NAMESPACE;
    const review: ConfirmWriteItem[] = [
      { label: "Action", value: isEdit ? "Update connector" : "Create connector" },
      { label: "Kind", value: form.kind },
      {
        label: "Connector",
        value: (
          <span className="mono">
            {ns}/{form.name.trim()}
          </span>
        ),
      },
    ];

    if (form.kind === "CloudProvider") {
      review.push({
        label: "AWS account",
        value: <span className="mono">{form.awsAccountId.trim()}</span>,
      });
      review.push({
        label: "Region",
        value: <span className="mono">{form.awsRegion.trim()}</span>,
      });
      const secretLabel = form.awsSecretName.trim()
        ? `${form.awsSecretNamespace.trim() || ns}/${form.awsSecretName.trim()}`
        : "";
      const authSummary =
        form.awsAuth === "serviceAccount"
          ? "IRSA (runner ServiceAccount)"
          : form.awsAuth === "static"
            ? `Static Secret (${secretLabel})`
            : `IRSA + Static Secret (${secretLabel})`;
      review.push({ label: "Credentials", value: authSummary });
      if (form.awsAssumeRoleArn.trim()) {
        review.push({
          label: "Assume role",
          value: <span className="mono">{form.awsAssumeRoleArn.trim()}</span>,
        });
      }
      return review;
    }

    if (form.clusterType === "eks") {
      review.push({ label: "Cluster type", value: "EKS" });
      review.push({
        label: "Cluster",
        value: (
          <span className="mono">
            {form.eksName.trim()} ({form.eksRegion.trim()})
          </span>
        ),
      });
    } else if (form.clusterType === "gke") {
      review.push({ label: "Cluster type", value: "GKE" });
      review.push({
        label: "Cluster",
        value: (
          <span className="mono">
            {form.gkeName.trim()} ({form.gkeProject.trim()} / {form.gkeLocation.trim()})
          </span>
        ),
      });
    } else {
      review.push({ label: "Cluster type", value: "Kubernetes" });
      const kcLabel = form.kubeconfigName.trim()
        ? `${form.kubeconfigNamespace.trim() || ns}/${form.kubeconfigName.trim()}`
        : "";
      review.push({
        label: "Access",
        value:
          form.k8sAccess === "inCluster"
            ? "In-cluster (runner ServiceAccount)"
            : `Kubeconfig Secret (${kcLabel})`,
      });
    }

    if (form.providerName.trim()) {
      review.push({
        label: "CloudProvider",
        value: (
          <span className="mono">
            {form.providerNamespace.trim() || ns}/{form.providerName.trim()}
          </span>
        ),
      });
    }
    return review;
  }

  return (
    <>
    <form className="stack" onSubmit={handleSubmit} noValidate>
      {isEdit && ownership ? (
        <div className="row">
          <OwnershipBadge ownership={ownership} showReference />
        </div>
      ) : null}

      {isReadOnly && ownership ? (
        <div className="banner banner--warning" role="alert" data-gitops-readonly="true">
          <strong>
            Read-only GitOps resource ({formatGitOpsTool(ownership.tool)}
            {ownership.reference ? `: ${ownership.reference}` : ""})
          </strong>
          <div>
            Edits and deletion are disabled to prevent GitOps drift. {ownership.reason ? `${ownership.reason} ` : ""}
            Change this connector in its Git repository.
          </div>
        </div>
      ) : null}

      {apiError ? (
        <div ref={errorBannerRef} className="banner banner--error" role="alert" data-conflict-error={apiError.status === 409 ? "true" : undefined}>
          <strong>{apiError.status === 409 ? "409 Conflict: " : `Error (${apiError.status}): `}</strong>
          <span>
            {apiError.status === 403 && apiError.code !== "reference_forbidden"
              ? `Your role may not ${isEdit ? "edit" : "create"} connectors in ${form.namespace.trim() || "this namespace"}.`
              : apiError.message}
          </span>
          {apiError.code === "conflict" ? <div style={{ marginTop: "0.35rem" }}>Reload the page to get the latest version, then reapply your change.</div> : null}
        </div>
      ) : null}

      {submitted && fieldErrorCount > 0 ? (
        <div className="banner banner--error" role="alert">
          Fix the {fieldErrorCount === 1 ? "highlighted field" : `${fieldErrorCount} highlighted fields`} before saving.
        </div>
      ) : null}

      <fieldset disabled={isReadOnly || submitting} style={{ border: "none", padding: 0, margin: 0 }}>
        <section className="panel">
          <h2 className="section-title">Connector</h2>
          <div className="stack" style={{ gap: "0.9rem" }}>
            <Segmented
              legend="Kind"
              name="connector-kind"
              value={form.kind}
              choices={KIND_CHOICES}
              disabled={isEdit}
              onChange={(value) => update("kind", value)}
            />
            <div className="grid-2">
              {textField("name", "Name", {
                placeholder: form.kind === "CloudProvider" ? "aws-prod" : "staging-cluster",
                disabled: isEdit,
                mono: true,
              })}
              {textField("namespace", "Namespace", {
                placeholder: DEFAULT_NAMESPACE,
                disabled: isEdit,
                mono: true,
                hint: isEdit ? undefined : "Plans in other namespaces can still use it by naming this namespace.",
              })}
            </div>
          </div>
        </section>

        {form.kind === "CloudProvider" ? (
          <section className="panel">
            <h2 className="section-title">AWS account</h2>
            <div className="stack" style={{ gap: "0.9rem" }}>
              <div className="grid-2">
                {textField("awsAccountId", "Account ID", { placeholder: "123456789012", mono: true })}
                {textField("awsRegion", "Region", { placeholder: "us-east-1", mono: true })}
              </div>
              {textField("awsAssumeRoleArn", "Role to assume (optional)", {
                placeholder: "arn:aws:iam::123456789012:role/hibernator-runner",
                mono: true,
                hint: "Assumed after the credentials below authenticate.",
              })}
              <Segmented
                legend="Credentials"
                name="connector-aws-auth"
                value={form.awsAuth}
                choices={AWS_AUTH_CHOICES}
                onChange={(value) => update("awsAuth", value)}
              />
              <p className="field__hint" style={{ margin: 0 }}>
                {form.awsAuth === "serviceAccount"
                  ? "The runner's ServiceAccount assumes an IAM role (IRSA). Annotate the runner ServiceAccount with the role ARN."
                  : form.awsAuth === "static"
                    ? "Access keys come from a Secret with AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY."
                    : "IRSA, with access keys from a Secret as well."}
              </p>
              {form.awsAuth !== "serviceAccount" ? (
                <div className="grid-2">
                  {textField("awsSecretName", "Secret name", { placeholder: "aws-credentials", mono: true, hint: secretHint })}
                  {textField("awsSecretNamespace", "Secret namespace", {
                    placeholder: form.namespace.trim() || DEFAULT_NAMESPACE,
                    mono: true,
                    hint: secretNamespaceHint,
                  })}
                </div>
              ) : null}
            </div>
          </section>
        ) : (
          <section className="panel">
            <h2 className="section-title">Cluster access</h2>
            <div className="stack" style={{ gap: "0.9rem" }}>
              <Segmented
                legend="Type"
                name="connector-cluster-type"
                value={form.clusterType}
                choices={CLUSTER_CHOICES}
                onChange={(value) => update("clusterType", value)}
              />
              {form.clusterType === "eks" ? (
                <>
                  <div className="grid-2">
                    {textField("eksName", "EKS cluster name", { placeholder: "prod", mono: true })}
                    {textField("eksRegion", "Region", { placeholder: "us-east-1", mono: true })}
                  </div>
                  {providerFields(true)}
                </>
              ) : null}
              {form.clusterType === "gke" ? (
                <>
                  <div className="grid-2">
                    {textField("gkeName", "GKE cluster name", { placeholder: "prod", mono: true })}
                    {textField("gkeProject", "GCP project", { placeholder: "my-project", mono: true })}
                  </div>
                  <div className="grid-2">
                    {textField("gkeLocation", "Location", { placeholder: "us-central1", mono: true })}
                  </div>
                  {providerFields(false)}
                </>
              ) : null}
              {form.clusterType === "k8s" ? (
                <>
                  <Segmented
                    legend="Access"
                    name="connector-k8s-access"
                    value={form.k8sAccess}
                    choices={K8S_ACCESS_CHOICES}
                    onChange={(value) => update("k8sAccess", value)}
                  />
                  {form.k8sAccess === "kubeconfig" ? (
                    <div className="grid-2">
                      {textField("kubeconfigName", "Kubeconfig Secret name", {
                        placeholder: "staging-kubeconfig",
                        mono: true,
                        hint: secretHint,
                      })}
                      {textField("kubeconfigNamespace", "Secret namespace", {
                        placeholder: form.namespace.trim() || DEFAULT_NAMESPACE,
                        mono: true,
                        hint: secretNamespaceHint,
                      })}
                    </div>
                  ) : (
                    <p className="field__hint" style={{ margin: 0 }}>
                      The runner uses its own ServiceAccount to reach the cluster it runs in.
                    </p>
                  )}
                  {providerFields(false)}
                </>
              ) : null}
            </div>
          </section>
        )}
      </fieldset>

      <section className="panel" aria-labelledby="connector-yaml-heading">
        <div className="panel__header">
          <div>
            <h2 id="connector-yaml-heading" className="section-title" style={{ margin: 0 }}>
              YAML preview
            </h2>
            <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
              What the console will apply. The API also adds the managed-by labels.
            </p>
          </div>
        </div>
        <pre className="yaml-block">
          <code>{preview}</code>
        </pre>
      </section>

      <div className="actions">
        {!isReadOnly ? (
          <button type="submit" className="btn btn--primary" disabled={submitting}>
            {submitting ? "Saving..." : isEdit ? "Save connector" : "Create connector"}
          </button>
        ) : null}
        <AppLink
          href={
            isEdit && initialConnector
              ? connectorHref(initialConnector.kind, initialConnector.metadata.namespace, initialConnector.metadata.name)
              : "/connectors"
          }
          className="btn"
        >
          Cancel
        </AppLink>
      </div>
    </form>
    {pendingConfirm ? (
      <ConfirmWriteDialog
        title={isEdit ? `Confirm ${form.kind} updates` : `Confirm ${form.kind} creation`}
        description="Review the connector details before applying changes. Secret contents are never displayed."
        items={buildReviewItems()}
        confirmLabel={isEdit ? "Save connector" : "Create connector"}
        busyLabel={isEdit ? "Saving..." : "Creating..."}
        submitting={submitting}
        error={dialogError || undefined}
        onConfirm={() => void confirmWrite()}
        onCancel={() => {
          setPendingConfirm(false);
          setDialogError("");
        }}
      />
    ) : null}
    </>
  );
}
