package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

var _ resource.Resource = &KubernetesSecretResource{}

func NewKubernetesSecretResource() resource.Resource { return &KubernetesSecretResource{} }

// KubernetesSecretResource writes the source straight into a Kubernetes
// Secret. With a fields source, each field becomes its own data key;
// otherwise the value is stored under `key`.
type KubernetesSecretResource struct{}

type kubernetesSecretModel struct {
	ID              tftypes.String     `tfsdk:"id"`
	Namespace       tftypes.String     `tfsdk:"namespace"`
	Name            tftypes.String     `tfsdk:"name"`
	Type            tftypes.String     `tfsdk:"type"`
	Key             tftypes.String     `tfsdk:"key"`
	Labels          tftypes.Map        `tfsdk:"labels"`
	Annotations     tftypes.Map        `tfsdk:"annotations"`
	KubeconfigPath  tftypes.String     `tfsdk:"kubeconfig_path"`
	KubeContext     tftypes.String     `tfsdk:"kubeconfig_context"`
	SourceValueHash tftypes.String     `tfsdk:"source_value_hash"`
	Source          *secretSourceModel `tfsdk:"source"`
}

func (m *kubernetesSecretModel) source() *secretSourceModel { return m.Source }
func (m *kubernetesSecretModel) setHash(h string)           { m.SourceValueHash = tftypes.StringValue(h) }

const managedByLabel = "app.kubernetes.io/managed-by"

func (r *KubernetesSecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_kubernetes_secret"
}

func (r *KubernetesSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = rschema.Schema{
		Description: "Pushes a secret into a Kubernetes Secret. With a fields source, each field becomes its own data key. " +
			"Push-only: does not detect changes made directly in the cluster.",
		Attributes: map[string]rschema.Attribute{
			"id": idAttribute("<namespace>/<name>."),
			"namespace": rschema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString("default"),
				Description:   "Namespace. Defaults to \"default\". Changing it replaces the Secret.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": replaceString("Secret name. Changing it replaces the Secret.", true),
			"type": rschema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString("Opaque"),
				Description:   "Secret type, e.g. Opaque or kubernetes.io/dockerconfigjson. Changing it replaces the Secret.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"key": rschema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("value"),
				Description: "Data key for a single-value source. Ignored with fields, where each field is its own key. Defaults to \"value\".",
			},
			"labels":      rschema.MapAttribute{Optional: true, ElementType: tftypes.StringType, Description: "Labels to set on the Secret. app.kubernetes.io/managed-by=terraform-secret-sync is always added."},
			"annotations": rschema.MapAttribute{Optional: true, ElementType: tftypes.StringType, Description: "Annotations to set on the Secret."},
			"kubeconfig_path": rschema.StringAttribute{
				Optional:    true,
				Description: "Path to a kubeconfig. Falls back to KUBECONFIG, ~/.kube/config, then in-cluster config.",
			},
			"kubeconfig_context": rschema.StringAttribute{
				Optional:    true,
				Description: "kubeconfig context to use. Defaults to the current context.",
			},
			"source_value_hash": sourceHashAttribute(),
		},
		Blocks: map[string]rschema.Block{"source": sourceBlock()},
	}
}

// kubeClient is a variable so tests can swap in a fake clientset.
var kubeClient = func(path, kubeContext string) (kubernetes.Interface, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if path != "" {
		rules.ExplicitPath = path
	}
	overrides := &clientcmd.ConfigOverrides{CurrentContext: kubeContext}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
	if err != nil {
		if path != "" || kubeContext != "" {
			return nil, fmt.Errorf("unable to load kubeconfig: %w", err)
		}
		inCluster, ierr := rest.InClusterConfig()
		if ierr != nil {
			return nil, fmt.Errorf("no kubeconfig found and not running in a cluster: %w", err)
		}
		cfg = inCluster
	}
	return kubernetes.NewForConfig(cfg)
}

// secretData turns the resolved source into Secret data. A fields-only
// source resolves to a JSON object of strings, which is split into keys.
func secretData(m *kubernetesSecretModel, value string) (map[string][]byte, error) {
	if s := m.Source; s != nil && len(s.Fields) > 0 && len(configured(s.backends())) == 0 {
		var fields map[string]string
		if err := json.Unmarshal([]byte(value), &fields); err != nil {
			return nil, fmt.Errorf("unable to split fields into Secret keys: %w", err)
		}
		data := make(map[string][]byte, len(fields))
		for k, v := range fields {
			data[k] = []byte(v)
		}
		return data, nil
	}
	return map[string][]byte{m.Key.ValueString(): []byte(value)}, nil
}

func (r *KubernetesSecretResource) push(ctx context.Context, m *kubernetesSecretModel, value string, isCreate bool) error {
	client, err := kubeClient(m.KubeconfigPath.ValueString(), m.KubeContext.ValueString())
	if err != nil {
		return err
	}
	data, err := secretData(m, value)
	if err != nil {
		return err
	}
	labels := stringMap(ctx, m.Labels)
	labels[managedByLabel] = "terraform-secret-sync"
	ns, name := m.Namespace.ValueString(), m.Name.ValueString()
	secrets := client.CoreV1().Secrets(ns)

	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels, Annotations: stringMap(ctx, m.Annotations)},
		Type:       corev1.SecretType(m.Type.ValueString()),
		Data:       data,
	}

	existing, err := secrets.Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		if _, err := secrets.Create(ctx, desired, metav1.CreateOptions{FieldManager: "terraform-secret-sync"}); err != nil {
			return fmt.Errorf("creating Secret %s/%s: %w", ns, name, err)
		}
	case err != nil:
		return fmt.Errorf("reading Secret %s/%s: %w", ns, name, err)
	default:
		existing.Labels, existing.Annotations, existing.Data = desired.Labels, desired.Annotations, desired.Data
		existing.StringData = nil
		if _, err := secrets.Update(ctx, existing, metav1.UpdateOptions{FieldManager: "terraform-secret-sync"}); err != nil {
			return fmt.Errorf("updating Secret %s/%s: %w", ns, name, err)
		}
	}
	m.ID = tftypes.StringValue(ns + "/" + name)
	return nil
}

func (r *KubernetesSecretResource) remove(ctx context.Context, m *kubernetesSecretModel) error {
	client, err := kubeClient(m.KubeconfigPath.ValueString(), m.KubeContext.ValueString())
	if err != nil {
		return err
	}
	err = client.CoreV1().Secrets(m.Namespace.ValueString()).Delete(ctx, m.Name.ValueString(), metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

func (r *KubernetesSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	syncCreate[kubernetesSecretModel](ctx, r, req, resp, "Kubernetes Secret")
}

func (r *KubernetesSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	syncRead[kubernetesSecretModel](ctx, req, resp)
}

func (r *KubernetesSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	syncUpdate[kubernetesSecretModel](ctx, r, req, resp, "Kubernetes Secret")
}

func (r *KubernetesSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	syncDelete[kubernetesSecretModel](ctx, r, req, resp, "Kubernetes Secret")
}
