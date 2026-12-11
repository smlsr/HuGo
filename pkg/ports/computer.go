package ports

import (
	"context"
	"errors"
	"time"
)

// Shared and computer-domain sentinel errors returned by Provider and Box implementations.
var (
	// ErrPathEscape is returned when a file path or working directory resolves outside the computer home directory.
	ErrPathEscape = errors.New("ports: path escapes computer home directory")
	// ErrComputerNotFound is returned when a computer reference does not match an active machine.
	ErrComputerNotFound = errors.New("ports: computer not found")
	// ErrComputerNotRunning is returned when an operation requires a running computer.
	ErrComputerNotRunning = errors.New("ports: computer not running")
	// ErrProviderUnavailable is returned when a computer provider backend cannot be reached.
	ErrProviderUnavailable = errors.New("ports: computer provider unavailable")
	// ErrProviderRateLimited is returned when a computer provider rejects a request due to rate limiting.
	ErrProviderRateLimited = errors.New("ports: computer provider rate limited")
	// ErrBoxLeaseLost is returned when an input or control request carries a stale or missing fencing token.
	ErrBoxLeaseLost = errors.New("ports: box control lease lost")
	// ErrBoxForbidden is returned when a session lacks the capability required for an action.
	ErrBoxForbidden = errors.New("ports: box capability forbidden")
	// ErrBoxKeyChanged is returned when hugo-boxd presents a different public key than the pinned identity.
	ErrBoxKeyChanged = errors.New("ports: box identity key changed")
	// ErrBoxFileNotFound is returned when a file or directory does not exist inside a computer.
	ErrBoxFileNotFound = errors.New("ports: box file not found")
	// ErrBoxFileTooLarge is returned when a file read or write exceeds BoxMaxFileBytes.
	ErrBoxFileTooLarge = errors.New("ports: box file exceeds maximum size")
	// ErrBoxDirNotEmpty is returned when a non-recursive delete targets a directory that still has entries.
	ErrBoxDirNotEmpty = errors.New("ports: box directory not empty")
	// ErrBoxIsDir is returned when a file write targets an existing directory path.
	ErrBoxIsDir = errors.New("ports: box path is a directory")
	// ErrBoxNotDir is returned when a path traverses through an existing regular file as a parent directory.
	ErrBoxNotDir = errors.New("ports: box ancestor path is not a directory")
)

// ComputerSize names a companion computer hardware tier.
type ComputerSize string

const (
	// ComputerSizeSmall represents a 2 vCPU / 4 GB companion computer.
	ComputerSizeSmall ComputerSize = "small"
	// ComputerSizeStandard represents a 4 vCPU / 8 GB companion computer.
	ComputerSizeStandard ComputerSize = "standard"
	// ComputerSizeLarge represents an 8 vCPU / 16 GB companion computer.
	ComputerSizeLarge ComputerSize = "large"
)

// State represents the lifecycle state of a companion computer.
type State string

const (
	// StateCreating indicates the machine has been allocated and is booting.
	StateCreating State = "creating"
	// StateRunning indicates the machine is running and ready to serve hugo-boxd traffic.
	StateRunning State = "running"
	// StateStopped indicates the machine is halted while preserving its persistent disk.
	StateStopped State = "stopped"
	// StatePaused indicates the machine is suspended with both memory and disk preserved.
	StatePaused State = "paused"
	// StateGone indicates the machine and its disk have been destroyed or no longer exist.
	StateGone State = "gone"
	// StateError indicates the machine is in a failed state reported by the provider.
	StateError State = "error"
)

// Capabilities describes optional lifecycle and runtime features supported by a Provider.
type Capabilities struct {
	// Pause reports whether the provider supports memory-preserving suspend/pause.
	Pause bool `json:"pause"`
	// PersistentDisk reports whether files under BoxHomeDir survive Stop and Start.
	PersistentDisk bool `json:"persistent_disk"`
	// BillsWhileRunning reports whether the provider meters compute time while a machine runs.
	BillsWhileRunning bool `json:"bills_while_running"`
	// Desktop reports whether machines run a graphical desktop with Xvfb and Chromium.
	Desktop bool `json:"desktop"`
}

// ProviderCredentialField describes a credential or configuration field required by a Provider.
type ProviderCredentialField struct {
	// Key is the configuration or secret key identifier.
	Key string `json:"key"`
	// Label is the human-readable label rendered in provider configuration UIs.
	Label string `json:"label"`
	// Secret indicates the field holds sensitive material that must be masked and stored securely.
	Secret bool `json:"secret,omitempty"`
	// Required indicates whether a non-empty value must be supplied before Create can succeed.
	Required bool `json:"required,omitempty"`
	// Placeholder provides an example value shown in UI forms.
	Placeholder string `json:"placeholder,omitempty"`
}

// ProviderDescriptor describes a computer Provider for pickers, validation, and lifecycle management.
type ProviderDescriptor struct {
	// ID is the stable provider identifier matching Provider.ID.
	ID string `json:"id"`
	// Label is the human-readable provider display name.
	Label string `json:"label"`
	// Credentials lists the credential fields needed to authenticate with the provider.
	Credentials []ProviderCredentialField `json:"credentials,omitempty"`
	// Sizes lists the supported hardware tiers.
	Sizes []ComputerSize `json:"sizes,omitempty"`
	// Regions lists the supported deployment regions.
	Regions []string `json:"regions,omitempty"`
	// Capabilities reports the provider's lifecycle and desktop capabilities.
	Capabilities Capabilities `json:"capabilities"`
}

// Spec specifies the configuration for creating a companion computer.
type Spec struct {
	// ComputerID is the stable HUGO computer ULID.
	ComputerID string `json:"computer_id"`
	// BotID optionally identifies the primary bot assigned to the computer.
	BotID string `json:"bot_id,omitempty"`
	// Size selects the CPU and memory tier.
	Size ComputerSize `json:"size"`
	// Region selects the provider region, when applicable.
	Region string `json:"region,omitempty"`
	// Image is the container or VM image reference to boot (e.g., registry.hugo.example/computer:<version>).
	Image string `json:"image,omitempty"`
	// BoxToken is the per-computer bearer token injected as HUGO_BOX_TOKEN; omitted from JSON serialization.
	BoxToken string `json:"-"`
	// Timezone is the IANA timezone injected as TZ.
	Timezone string `json:"timezone,omitempty"`
	// Locale is the POSIX locale injected into the machine environment.
	Locale string `json:"locale,omitempty"`
	// Labels attaches provider metadata (such as account and bot identifiers) for cleanup sweeps.
	Labels map[string]string `json:"labels,omitempty"`
}

// Ref uniquely identifies a provisioned companion computer at a specific Provider.
type Ref struct {
	// Provider is the Provider.ID that owns the machine.
	Provider string `json:"provider"`
	// ProviderRef is the provider-specific identifier (container ID, Fly app/machine ID, or E2B sandbox ID).
	ProviderRef string `json:"provider_ref"`
	// Region is the provider region where the machine was provisioned.
	Region string `json:"region,omitempty"`
}

// Endpoint describes how hugod connects to hugo-boxd on a running computer.
type Endpoint struct {
	// URL is the WebSocket URL to hugo-boxd (e.g., wss://<app>.fly.dev/box or ws://127.0.0.1:<port>/box).
	URL string `json:"url"`
	// Headers carries provider-specific routing headers (e.g., fly-force-instance-id).
	Headers map[string]string `json:"headers,omitempty"`
}

// MachineInfo summarizes a provider-managed machine returned by ProviderLister.List.
type MachineInfo struct {
	// Ref identifies the machine at the provider.
	Ref Ref `json:"ref"`
	// State is the machine's current lifecycle state.
	State State `json:"state"`
	// Labels holds the provider metadata attached at Create time.
	Labels map[string]string `json:"labels,omitempty"`
	// CreatedAt is the timestamp when the machine was created.
	CreatedAt time.Time `json:"created_at"`
}

// Provider manages the machine lifecycle of companion computers and exposes how to reach hugo-boxd.
// Implementations must not execute in-box commands directly; all in-box operations go through Box.
type Provider interface {
	// ID returns the stable provider identifier ("host", "docker", "e2b", "fly", "fake").
	ID() string
	// Describe returns static metadata, credential schema, supported sizes, regions, and capabilities.
	Describe() ProviderDescriptor
	// Create allocates a machine from the HUGO computer image and returns its Ref.
	Create(ctx context.Context, spec Spec) (*Ref, error)
	// Start resumes a stopped or paused machine while keeping its persistent disk intact.
	Start(ctx context.Context, ref Ref) error
	// Stop halts or pauses a running machine while keeping its persistent disk intact.
	Stop(ctx context.Context, ref Ref) error
	// Destroy permanently deletes the machine and its persistent disk.
	Destroy(ctx context.Context, ref Ref) error
	// State returns the current lifecycle state of the machine without starting or mutating it.
	State(ctx context.Context, ref Ref) (State, error)
	// Endpoint returns connection details for hugo-boxd on a running machine.
	Endpoint(ctx context.Context, ref Ref) (Endpoint, error)
}

// ProviderLister is an optional interface implemented by Providers that support listing machines
// by label for orphan cleanup sweeps.
type ProviderLister interface {
	// List returns all non-destroyed machines matching every key/value pair in labels.
	List(ctx context.Context, labels map[string]string) ([]MachineInfo, error)
}
