package cloud

import (
	"context"
	"fmt"
	"time"

	"phantomrelay/internal/model"
	"phantomrelay/internal/provision"
)

type ProvisionRequest struct {
	Account       model.CloudAccount
	NodeName      string
	Region        string
	Protocol      model.ProtocolType
	ListenPort    int
	Credential    string
	Multiplex     bool
	UoT           bool
	MirrorURL     string
	LocalPublicIP string
	AllowedCIDRs  []string
	AutoReleaseAt time.Time
	PoolName      string
}

// EffectiveCIDRs returns the normalized set of desired ingress CIDRs for this provision request,
// preferring AllowedCIDRs and falling back to LocalPublicIP (ignoring loopback/private IPs).
func (r ProvisionRequest) EffectiveCIDRs() []string {
	if len(r.AllowedCIDRs) > 0 {
		return BuildDesiredCIDRs("", "", "", false, r.AllowedCIDRs)
	}
	return BuildDesiredCIDRs(r.LocalPublicIP, "", "", false, nil)
}

type ProvisionResult struct {
	InstanceID      string
	EIPAllocationID string
	PublicIP        string
	DialHost        string
	ListenPort      int
	Region          string
	IsSpot          bool
}

type ManagedInstance struct {
	InstanceID string
	EIPID      string
	PublicIP   string
	Region     string
	Status     string
	CreatedAt  time.Time
	ExpireAt   time.Time
	PoolName   string
}

type AccountCheckResult struct {
	OK              bool             `json:"ok"`
	Provider        string           `json:"provider"`
	Message         string           `json:"message"`
	Currency        string           `json:"currency,omitempty"`
	AvailableAmount *float64         `json:"available_amount,omitempty"`
	CashAmount      *float64         `json:"cash_amount,omitempty"`
	FreezeAmount    *float64         `json:"freeze_amount,omitempty"`
	RegionsCount    int              `json:"regions_count,omitempty"`
	BalanceWarning  string           `json:"balance_warning,omitempty"`
	SpotCheck       *SpotCheckResult `json:"spot_check,omitempty"`
}

type SpotCheckResult struct {
	Supported      bool     `json:"supported"`
	Region         string   `json:"region"`
	InstanceType   string   `json:"instance_type,omitempty"`
	SpotPrice      *float64 `json:"spot_price,omitempty"`
	Currency       string   `json:"currency,omitempty"`
	TotalQuota     *int     `json:"total_quota,omitempty"`
	UsedQuota      *int     `json:"used_quota,omitempty"`
	RemainingQuota *int     `json:"remaining_quota,omitempty"`
	Message        string   `json:"message"`
	Reason         string   `json:"reason,omitempty"`
}

// AccountChecker is an optional interface implemented by cloud providers
// to verify AK/SK credentials and query account balance.
type AccountChecker interface {
	CheckAccount(ctx context.Context, acc model.CloudAccount) (*AccountCheckResult, error)
}

// SpotChecker is an optional interface implemented by cloud providers
// to perform a zero-cost preflight check on whether Spot instances can be launched.
type SpotChecker interface {
	CheckSpotEligibility(ctx context.Context, acc model.CloudAccount, region string) (*SpotCheckResult, error)
}

type RegionInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	MainlandCN bool   `json:"mainland_cn"`
}

// RegionLister is an optional interface implemented by cloud providers
// to dynamically query available regions using AK/SK.
type RegionLister interface {
	ListRegions(ctx context.Context, acc model.CloudAccount) ([]RegionInfo, error)
}

// InstancePriceQuote holds a live per-hour compute (and optional per-GB traffic) quote
// returned by a cloud provider's pricing API.
type InstancePriceQuote struct {
	HourlyPriceCNY       float64 `json:"hourly_price_cny"`
	OriginalPrice        float64 `json:"original_price"`
	Currency             string  `json:"currency"`
	TrafficPriceCNYPerGB float64 `json:"traffic_price_cny_per_gb,omitempty"`
	Source               string  `json:"source"`
}

// PriceQuoter is an optional interface implemented by cloud providers to fetch
// live instance & traffic pricing at node creation time.
type PriceQuoter interface {
	QuoteInstancePrice(ctx context.Context, acc model.CloudAccount, region string, isSpot bool) (*InstancePriceQuote, error)
}

// BillingFetcher is an optional interface implemented by cloud providers to fetch
// real-time account balance and official monthly billing totals.
type BillingFetcher interface {
	FetchCloudBilling(ctx context.Context, acc model.CloudAccount, billingCycle string) (*model.CloudBillSnapshot, error)
}

// OrphanEIPReaper is an optional interface implemented by cloud providers to sweep
// unattached/idle EIPs tagged managed-by=phantomrelay so no idle EIP leaks occur.
type OrphanEIPReaper interface {
	ReapOrphanEIPs(ctx context.Context, acc model.CloudAccount) (int, error)
}

// SecurityGroupCIDRSyncer is an optional interface implemented by cloud providers to
// declaratively reconcile all PhantomRelay-managed ingress rules (IPv4 + IPv6 CIDRs)
// without touching any user-managed rules in the same security group.
type SecurityGroupCIDRSyncer interface {
	SyncSecurityGroupCIDRs(ctx context.Context, acc model.CloudAccount, region string, desiredCIDRs []string) error
}

// DefaultUSDToCNY is used to normalize USD-denominated AWS quotes/bills into CNY.
const DefaultUSDToCNY = 7.25

// Provider defines the unified multi-cloud orchestration interface.
type Provider interface {
	Type() model.ProviderType
	CreateInstance(ctx context.Context, req ProvisionRequest) (*ProvisionResult, error)
	DestroyInstance(ctx context.Context, acc model.CloudAccount, region, instanceID, eipID string) error
	SwapEIP(ctx context.Context, acc model.CloudAccount, node model.Node) (newIP, newEIPID string, newPort int, err error)
	RenewLease(ctx context.Context, acc model.CloudAccount, region, instanceID string, newReleaseAt time.Time) error
	SyncSecurityGroup(ctx context.Context, acc model.CloudAccount, region, oldIP, newIP string) error
	ListManagedInstances(ctx context.Context, acc model.CloudAccount) ([]ManagedInstance, error)
}

type Registry struct {
	providers map[model.ProviderType]Provider
}

func NewRegistry(providers ...Provider) *Registry {
	m := make(map[model.ProviderType]Provider, len(providers))
	for _, p := range providers {
		m[p.Type()] = p
	}
	return &Registry{providers: m}
}

func (r *Registry) Get(t model.ProviderType) (Provider, error) {
	p, ok := r.providers[t]
	if !ok {
		return nil, fmt.Errorf("cloud provider %q not registered", t)
	}
	return p, nil
}

func BuildUserData(req ProvisionRequest) (string, error) {
	ttlMin := int(time.Until(req.AutoReleaseAt).Minutes())
	if ttlMin < 15 {
		ttlMin = 120
	}
	return provision.RenderCloudInit(provision.NodeBootstrapParams{
		NodeName:         req.NodeName,
		Protocol:         req.Protocol,
		ListenPort:       req.ListenPort,
		Credential:       req.Credential,
		MultiplexEnabled: req.Multiplex,
		UoTEnabled:       req.UoT,
		MirrorURL:        req.MirrorURL,
		TTLMinutes:       ttlMin,
	})
}
