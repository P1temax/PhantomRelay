package cloud

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"phantomrelay/internal/model"
)

// AliyunProvider implements Aliyun ECS & VPC OpenAPI (RPC Signature v1.0)
// supporting SpotAsPriceGo, AutoReleaseTime lease renewal, EIP hot swap,
// Tag-based orphan reaping, and SecurityGroup /32 synchronization.
type AliyunProvider struct {
	httpClient *http.Client
}

func NewAliyunProvider() *AliyunProvider {
	return &AliyunProvider{
		httpClient: &http.Client{Timeout: 25 * time.Second},
	}
}

func (p *AliyunProvider) Type() model.ProviderType {
	return model.ProviderAliyun
}

// CheckAccount validates Aliyun AK/SK via ECS DescribeRegions and queries balance via BSS QueryAccountBalance.
func (p *AliyunProvider) CheckAccount(ctx context.Context, acc model.CloudAccount) (*AccountCheckResult, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return &AccountCheckResult{
			OK:       false,
			Provider: string(model.ProviderAliyun),
			Message:  "AccessKey ID / Secret 不能为空",
		}, nil
	}

	var regResp struct {
		Regions struct {
			Region []struct {
				RegionId string `json:"RegionId"`
			} `json:"Region"`
		} `json:"Regions"`
	}
	if err := p.callRPC(ctx, "https://ecs.aliyuncs.com/", "2014-05-26", acc, map[string]string{
		"Action": "DescribeRegions",
	}, &regResp); err != nil {
		return &AccountCheckResult{
			OK:       false,
			Provider: string(model.ProviderAliyun),
			Message:  err.Error(),
		}, nil
	}

	res := &AccountCheckResult{
		OK:           true,
		Provider:     string(model.ProviderAliyun),
		Message:      "AK/SK 认证通过，ECS 接口连通正常",
		Currency:     "CNY",
		RegionsCount: len(regResp.Regions.Region),
	}

	var balResp struct {
		Data struct {
			AvailableAmount     string `json:"AvailableAmount"`
			AvailableCashAmount string `json:"AvailableCashAmount"`
			Currency            string `json:"Currency"`
		} `json:"Data"`
	}
	if err := p.callRPC(ctx, "https://business.aliyuncs.com/", "2017-12-14", acc, map[string]string{
		"Action": "QueryAccountBalance",
	}, &balResp); err != nil {
		res.BalanceWarning = fmt.Sprintf("余额查询失败（如需查看余额请授予 AliyunBSSReadOnlyAccess）: %v", err)
	} else {
		if balResp.Data.Currency != "" {
			res.Currency = balResp.Data.Currency
		}
		if v, err := parseAmountString(balResp.Data.AvailableAmount); err == nil {
			res.AvailableAmount = &v
		}
		if v, err := parseAmountString(balResp.Data.AvailableCashAmount); err == nil {
			res.CashAmount = &v
		}
	}
	return res, nil
}

// ListRegions queries all available Aliyun ECS regions via DescribeRegions.
func (p *AliyunProvider) ListRegions(ctx context.Context, acc model.CloudAccount) ([]RegionInfo, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return nil, fmt.Errorf("请先填写阿里云 AccessKey ID / Secret")
	}
	var regResp struct {
		Regions struct {
			Region []struct {
				RegionId  string `json:"RegionId"`
				LocalName string `json:"LocalName"`
			} `json:"Region"`
		} `json:"Regions"`
	}
	if err := p.callRPC(ctx, "https://ecs.aliyuncs.com/", "2014-05-26", acc, map[string]string{
		"Action":         "DescribeRegions",
		"AcceptLanguage": "zh-CN",
	}, &regResp); err != nil {
		return nil, err
	}
	out := make([]RegionInfo, 0, len(regResp.Regions.Region))
	for _, r := range regResp.Regions.Region {
		if r.RegionId == "" {
			continue
		}
		name := r.LocalName
		if name == "" {
			name = r.RegionId
		}
		mainland := strings.HasPrefix(r.RegionId, "cn-") && r.RegionId != "cn-hongkong"
		out = append(out, RegionInfo{
			ID:         r.RegionId,
			Name:       name,
			MainlandCN: mainland,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MainlandCN != out[j].MainlandCN {
			return out[i].MainlandCN
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// CheckSpotEligibility checks Aliyun Spot instance availability and balance threshold (zero cost).
func (p *AliyunProvider) CheckSpotEligibility(ctx context.Context, acc model.CloudAccount, region string) (*SpotCheckResult, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return &SpotCheckResult{
			Supported: false,
			Region:    region,
			Message:   "请先填写阿里云 AccessKey ID / Secret",
		}, nil
	}
	region = strings.TrimSpace(region)
	if region == "" && len(acc.Regions) > 0 {
		region = strings.TrimSpace(acc.Regions[0])
	}
	if region == "" {
		region = "cn-hangzhou"
	}

	res := &SpotCheckResult{Region: region}

	// 1. Check Spot stock in the region via DescribeAvailableResource
	var availResp struct {
		AvailableZones struct {
			AvailableZone []struct {
				Status             string `json:"Status"`
				AvailableResources struct {
					AvailableResource []struct {
						SupportedResources struct {
							SupportedResource []struct {
								Value  string `json:"Value"`
								Status string `json:"Status"`
							} `json:"SupportedResource"`
						} `json:"SupportedResources"`
					} `json:"AvailableResource"`
				} `json:"AvailableResources"`
			} `json:"AvailableZone"`
		} `json:"AvailableZones"`
	}
	err := p.callRPC(ctx, "https://ecs.aliyuncs.com/", "2014-05-26", acc, map[string]string{
		"Action":              "DescribeAvailableResource",
		"RegionId":            region,
		"DestinationResource": "InstanceType",
		"InstanceChargeType":  "PostPaid",
		"SpotStrategy":        "SpotAsPriceGo",
	}, &availResp)
	if err != nil {
		res.Supported = false
		res.Message = "阿里云抢占库存查询失败"
		res.Reason = err.Error()
		return res, nil
	}

	foundType := ""
	for _, z := range availResp.AvailableZones.AvailableZone {
		if z.Status != "Available" {
			continue
		}
		for _, ar := range z.AvailableResources.AvailableResource {
			for _, sr := range ar.SupportedResources.SupportedResource {
				if sr.Status == "Available" && sr.Value != "" {
					foundType = sr.Value
					break
				}
			}
			if foundType != "" {
				break
			}
		}
		if foundType != "" {
			break
		}
	}
	if foundType == "" {
		res.Supported = false
		res.Message = fmt.Sprintf("地域 %s 当前无可用抢占式机型库存", region)
		return res, nil
	}
	res.InstanceType = foundType

	// 2. Best-effort check balance threshold (Aliyun requires >= 100 CNY for PostPaid/Spot ECS)
	var balResp struct {
		Data struct {
			AvailableAmount string `json:"AvailableAmount"`
		} `json:"Data"`
	}
	if bErr := p.callRPC(ctx, "https://business.aliyuncs.com/", "2017-12-14", acc, map[string]string{
		"Action": "QueryAccountBalance",
	}, &balResp); bErr == nil {
		if amt, pErr := parseAmountString(balResp.Data.AvailableAmount); pErr == nil && amt < 100 {
			res.Supported = false
			res.Message = fmt.Sprintf("不可开通：当前余额 ¥%.2f 低于阿里云 ¥100 抢占/按量门槛", amt)
			res.Reason = "阿里云创建按量/抢占式 ECS 通常要求账户可用余额 ≥ ¥100。"
			return res, nil
		}
	}

	res.Supported = true
	res.Message = fmt.Sprintf("可开通抢占式实例（%s 可用机型如 %s）", region, foundType)
	return res, nil
}

func parseAmountString(raw string) (float64, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	return strconv.ParseFloat(cleaned, 64)
}

func (p *AliyunProvider) CreateInstance(ctx context.Context, req ProvisionRequest) (*ProvisionResult, error) {
	if req.Account.AccessKeyID == "" || req.Account.AccessKeySecret == "" {
		return nil, fmt.Errorf("aliyun access key / secret required")
	}
	userData, err := BuildUserData(req)
	if err != nil {
		return nil, err
	}

	region := req.Region
	if region == "" && len(req.Account.Regions) > 0 {
		region = req.Account.Regions[0]
	}
	if region == "" {
		region = "cn-hangzhou"
	}

	instanceType := req.Account.InstanceType
	if instanceType == "" {
		instanceType = "ecs.e-c1m1.large"
	}
	imageID := req.Account.ImageID
	if imageID == "" {
		imageID = "ubuntu_22_04_x64_20G_alibase_20240220.vhd"
	}
	bw := req.Account.BandwidthLimitMbps
	if bw <= 0 {
		bw = 10
	}

	// Ensure SecurityGroup allows only local public IP /32 if configured
	if req.Account.SecurityGroupID != "" && req.LocalPublicIP != "" {
		_ = p.SyncSecurityGroup(ctx, req.Account, region, "", req.LocalPublicIP)
	}

	params := map[string]string{
		"Action":                  "RunInstances",
		"RegionId":                region,
		"ImageId":                 imageID,
		"InstanceType":            instanceType,
		"InstanceName":            req.NodeName,
		"InstanceChargeType":      "PostPaid",
		"InternetChargeType":      "PayByTraffic",
		"InternetMaxBandwidthOut": strconv.Itoa(bw),
		"Amount":                  "1",
		"UserData":                base64.StdEncoding.EncodeToString([]byte(userData)),
		"AutoReleaseTime":         req.AutoReleaseAt.UTC().Format("2006-01-02T15:04:05Z"),
		"Tag.1.Key":               "managed-by",
		"Tag.1.Value":             "phantomrelay",
		"Tag.2.Key":               "pool",
		"Tag.2.Value":             req.PoolName,
		"Tag.3.Key":               "expire-at",
		"Tag.3.Value":             strconv.FormatInt(req.AutoReleaseAt.Unix(), 10),
	}
	if req.Account.SpotEnabled {
		params["SpotStrategy"] = "SpotAsPriceGo"
	}
	if req.Account.SecurityGroupID != "" {
		params["SecurityGroupId"] = req.Account.SecurityGroupID
	}
	if req.Account.VSwitchID != "" {
		params["VSwitchId"] = req.Account.VSwitchID
	}

	var resp struct {
		InstanceIdSets struct {
			InstanceIdSet []string `json:"InstanceIdSet"`
		} `json:"InstanceIdSets"`
	}
	if err := p.callECS(ctx, req.Account, region, params, &resp); err != nil {
		return nil, err
	}
	if len(resp.InstanceIdSets.InstanceIdSet) == 0 {
		return nil, fmt.Errorf("aliyun RunInstances returned empty InstanceIdSet")
	}
	instanceID := resp.InstanceIdSets.InstanceIdSet[0]

	// Poll briefly for public IP assignment
	publicIP, err := p.waitPublicIP(ctx, req.Account, region, instanceID)
	if err != nil {
		return nil, err
	}

	return &ProvisionResult{
		InstanceID: instanceID,
		PublicIP:   publicIP,
		DialHost:   publicIP,
		ListenPort: req.ListenPort,
		Region:     region,
		IsSpot:     req.Account.SpotEnabled,
	}, nil
}

func (p *AliyunProvider) waitPublicIP(ctx context.Context, acc model.CloudAccount, region, instanceID string) (string, error) {
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		var resp struct {
			Instances struct {
				Instance []struct {
					PublicIpAddress struct {
						IpAddress []string `json:"IpAddress"`
					} `json:"PublicIpAddress"`
					EipAddress struct {
						IpAddress string `json:"IpAddress"`
					} `json:"EipAddress"`
				} `json:"Instance"`
			} `json:"Instances"`
		}
		err := p.callECS(ctx, acc, region, map[string]string{
			"Action":      "DescribeInstances",
			"RegionId":    region,
			"InstanceIds": fmt.Sprintf(`["%s"]`, instanceID),
		}, &resp)
		if err == nil && len(resp.Instances.Instance) > 0 {
			inst := resp.Instances.Instance[0]
			if inst.EipAddress.IpAddress != "" {
				return inst.EipAddress.IpAddress, nil
			}
			if len(inst.PublicIpAddress.IpAddress) > 0 {
				return inst.PublicIpAddress.IpAddress[0], nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return "", fmt.Errorf("timeout waiting for aliyun instance %s public IP", instanceID)
}

func (p *AliyunProvider) findInstanceEIPs(ctx context.Context, acc model.CloudAccount, region, instanceID string) []string {
	if instanceID == "" {
		return nil
	}
	var resp struct {
		EipAddresses struct {
			EipAddress []struct {
				AllocationId string `json:"AllocationId"`
			} `json:"EipAddress"`
		} `json:"EipAddresses"`
	}
	if err := p.callVPC(ctx, acc, region, map[string]string{
		"Action":               "DescribeEipAddresses",
		"RegionId":             region,
		"AssociatedInstanceId": instanceID,
	}, &resp); err != nil {
		return nil
	}
	var ids []string
	for _, e := range resp.EipAddresses.EipAddress {
		if e.AllocationId != "" {
			ids = append(ids, e.AllocationId)
		}
	}
	return ids
}

// unassociateAndReleaseEIP unbinds an Aliyun EIP and retries ReleaseEipAddress until
// the async unassociate finishes (status Available) so no orphaned EIP is left billing.
func (p *AliyunProvider) unassociateAndReleaseEIP(ctx context.Context, acc model.CloudAccount, region, instanceID, eipID string) error {
	if eipID == "" {
		return nil
	}
	unassocParams := map[string]string{
		"Action":       "UnassociateEipAddress",
		"RegionId":     region,
		"AllocationId": eipID,
	}
	if instanceID != "" {
		unassocParams["InstanceId"] = instanceID
	}
	_ = p.callVPC(ctx, acc, region, unassocParams, nil)

	deadline := time.Now().Add(25 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		rErr := p.callVPC(ctx, acc, region, map[string]string{
			"Action":       "ReleaseEipAddress",
			"RegionId":     region,
			"AllocationId": eipID,
		}, nil)
		if rErr == nil || strings.Contains(rErr.Error(), "InvalidAllocationId.NotFound") {
			return nil
		}
		lastErr = rErr
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return lastErr
}

func (p *AliyunProvider) DestroyInstance(ctx context.Context, acc model.CloudAccount, region, instanceID, eipID string) error {
	eipSet := make(map[string]struct{})
	if eipID != "" {
		eipSet[eipID] = struct{}{}
	}
	for _, id := range p.findInstanceEIPs(ctx, acc, region, instanceID) {
		eipSet[id] = struct{}{}
	}
	for id := range eipSet {
		_ = p.unassociateAndReleaseEIP(ctx, acc, region, instanceID, id)
	}
	if instanceID == "" {
		return nil
	}
	return p.callECS(ctx, acc, region, map[string]string{
		"Action":     "DeleteInstance",
		"RegionId":   region,
		"InstanceId": instanceID,
		"Force":      "true",
	}, nil)
}

func (p *AliyunProvider) waitEIPAvailable(ctx context.Context, acc model.CloudAccount, region, eipID string) error {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var resp struct {
			EipAddresses struct {
				EipAddress []struct {
					AllocationId string `json:"AllocationId"`
					Status       string `json:"Status"`
				} `json:"EipAddress"`
			} `json:"EipAddresses"`
		}
		if err := p.callVPC(ctx, acc, region, map[string]string{
			"Action":       "DescribeEipAddresses",
			"RegionId":     region,
			"AllocationId": eipID,
		}, &resp); err == nil && len(resp.EipAddresses.EipAddress) > 0 {
			st := resp.EipAddresses.EipAddress[0].Status
			if st == "Available" {
				return nil
			}
			if st != "Associating" && st != "Unassociating" && st != "" {
				return fmt.Errorf("aliyun EIP %s unexpected status %q", eipID, st)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
	return fmt.Errorf("timeout waiting for aliyun EIP %s to become Available", eipID)
}

func (p *AliyunProvider) SwapEIP(ctx context.Context, acc model.CloudAccount, node model.Node) (string, string, int, error) {
	oldEIPID := node.EIPAllocationID
	// Check if instance already has an attached EIP before calling ConvertNatPublicIpToEip
	if oldEIPID == "" && node.InstanceID != "" {
		if existing := p.findInstanceEIPs(ctx, acc, node.Region, node.InstanceID); len(existing) > 0 {
			oldEIPID = existing[0]
		}
	}
	// If the instance currently has a standard NAT public IP (no EIPAllocationID),
	// convert it to an EIP first so Unassociate/AssociateEipAddress succeeds.
	if oldEIPID == "" && node.InstanceID != "" {
		if err := p.callECS(ctx, acc, node.Region, map[string]string{
			"Action":     "ConvertNatPublicIpToEip",
			"RegionId":   node.Region,
			"InstanceId": node.InstanceID,
		}, nil); err != nil {
			if !strings.Contains(err.Error(), "InvalidInstanceId.NotFoundPublicIp") && !strings.Contains(err.Error(), "NoPublicIp") {
				return "", "", 0, fmt.Errorf("convert aliyun public IP to EIP: %w", err)
			}
		} else {
			// Poll briefly for the converted EIP AllocationId
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				if existing := p.findInstanceEIPs(ctx, acc, node.Region, node.InstanceID); len(existing) > 0 {
					oldEIPID = existing[0]
					break
				}
				select {
				case <-ctx.Done():
					return "", "", 0, ctx.Err()
				case <-time.After(2 * time.Second):
				}
			}
		}
	}

	if oldEIPID != "" {
		_ = p.unassociateAndReleaseEIP(ctx, acc, node.Region, node.InstanceID, oldEIPID)
	}

	bw := acc.BandwidthLimitMbps
	if bw <= 0 {
		bw = 10
	}
	var alloc struct {
		AllocationId string `json:"AllocationId"`
		EipAddress   string `json:"EipAddress"`
	}
	if err := p.callVPC(ctx, acc, node.Region, map[string]string{
		"Action":             "AllocateEipAddress",
		"RegionId":           node.Region,
		"Bandwidth":          strconv.Itoa(bw),
		"InternetChargeType": "PayByTraffic",
		"Tag.1.Key":          "managed-by",
		"Tag.1.Value":        "phantomrelay",
	}, &alloc); err != nil {
		return "", "", 0, err
	}

	// Wait for the newly allocated EIP to reach Available status before associating
	if err := p.waitEIPAvailable(ctx, acc, node.Region, alloc.AllocationId); err != nil {
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 35*time.Second)
		_ = p.unassociateAndReleaseEIP(rbCtx, acc, node.Region, "", alloc.AllocationId)
		rbCancel()
		return "", "", 0, err
	}

	if err := p.callVPC(ctx, acc, node.Region, map[string]string{
		"Action":       "AssociateEipAddress",
		"RegionId":     node.Region,
		"AllocationId": alloc.AllocationId,
		"InstanceId":   node.InstanceID,
	}, nil); err != nil {
		// Rollback newly allocated EIP with a fresh context so an expiring swapCtx never leaks it
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 35*time.Second)
		_ = p.unassociateAndReleaseEIP(rbCtx, acc, node.Region, "", alloc.AllocationId)
		rbCancel()
		return "", "", 0, err
	}
	return alloc.EipAddress, alloc.AllocationId, node.ListenPort, nil
}

// ReapOrphanEIPs sweeps unattached (Available) Aliyun EIPs tagged managed-by=phantomrelay
// older than 2 minutes so no idle EIP leaks occur.
func (p *AliyunProvider) ReapOrphanEIPs(ctx context.Context, acc model.CloudAccount) (int, error) {
	reaped := 0
	regions := acc.Regions
	if len(regions) == 0 {
		regions = []string{"cn-hongkong"}
	}
	now := time.Now()
	for _, region := range regions {
		var resp struct {
			EipAddresses struct {
				EipAddress []struct {
					AllocationId   string `json:"AllocationId"`
					Status         string `json:"Status"`
					AllocationTime string `json:"AllocationTime"`
				} `json:"EipAddress"`
			} `json:"EipAddresses"`
		}
		if err := p.callVPC(ctx, acc, region, map[string]string{
			"Action":      "DescribeEipAddresses",
			"RegionId":    region,
			"Status":      "Available",
			"Tag.1.Key":   "managed-by",
			"Tag.1.Value": "phantomrelay",
			"PageSize":    "100",
		}, &resp); err != nil {
			continue
		}
		for _, e := range resp.EipAddresses.EipAddress {
			if e.AllocationId == "" || e.Status != "Available" {
				continue
			}
			if created, err := time.Parse(time.RFC3339, e.AllocationTime); err == nil && now.Sub(created) < 2*time.Minute {
				continue
			}
			if err := p.callVPC(ctx, acc, region, map[string]string{
				"Action":       "ReleaseEipAddress",
				"RegionId":     region,
				"AllocationId": e.AllocationId,
			}, nil); err == nil {
				reaped++
			}
		}
	}
	return reaped, nil
}

func (p *AliyunProvider) RenewLease(ctx context.Context, acc model.CloudAccount, region, instanceID string, newReleaseAt time.Time) error {
	return p.callECS(ctx, acc, region, map[string]string{
		"Action":          "ModifyInstanceAutoReleaseTime",
		"RegionId":        region,
		"InstanceId":      instanceID,
		"AutoReleaseTime": newReleaseAt.UTC().Format("2006-01-02T15:04:05Z"),
	}, nil)
}

func (p *AliyunProvider) SyncSecurityGroup(ctx context.Context, acc model.CloudAccount, region, oldIP, newIP string) error {
	if acc.SecurityGroupID == "" || newIP == "" {
		return nil
	}
	if oldIP != "" && oldIP != newIP {
		_ = p.callECS(ctx, acc, region, map[string]string{
			"Action":          "RevokeSecurityGroup",
			"RegionId":        region,
			"SecurityGroupId": acc.SecurityGroupID,
			"IpProtocol":      "all",
			"PortRange":       "-1/-1",
			"SourceCidrIp":    oldIP + "/32",
		}, nil)
	}
	return p.callECS(ctx, acc, region, map[string]string{
		"Action":          "AuthorizeSecurityGroup",
		"RegionId":        region,
		"SecurityGroupId": acc.SecurityGroupID,
		"IpProtocol":      "all",
		"PortRange":       "-1/-1",
		"SourceCidrIp":    newIP + "/32",
		"Description":     "phantomrelay-local-gateway",
	}, nil)
}

func (p *AliyunProvider) ListManagedInstances(ctx context.Context, acc model.CloudAccount) ([]ManagedInstance, error) {
	if acc.AccessKeyID == "" || acc.AccessKeySecret == "" {
		return nil, nil
	}
	var out []ManagedInstance
	for _, region := range acc.Regions {
		var resp struct {
			Instances struct {
				Instance []struct {
					InstanceId      string `json:"InstanceId"`
					Status          string `json:"Status"`
					AutoReleaseTime string `json:"AutoReleaseTime"`
					PublicIpAddress struct {
						IpAddress []string `json:"IpAddress"`
					} `json:"PublicIpAddress"`
					EipAddress struct {
						AllocationId string `json:"AllocationId"`
						IpAddress    string `json:"IpAddress"`
					} `json:"EipAddress"`
				} `json:"Instance"`
			} `json:"Instances"`
		}
		err := p.callECS(ctx, acc, region, map[string]string{
			"Action":      "DescribeInstances",
			"RegionId":    region,
			"Tag.1.Key":   "managed-by",
			"Tag.1.Value": "phantomrelay",
			"PageSize":    "100",
		}, &resp)
		if err != nil {
			continue
		}
		for _, inst := range resp.Instances.Instance {
			ip := inst.EipAddress.IpAddress
			if ip == "" && len(inst.PublicIpAddress.IpAddress) > 0 {
				ip = inst.PublicIpAddress.IpAddress[0]
			}
			exp, _ := time.Parse("2006-01-02T15:04:05Z", inst.AutoReleaseTime)
			out = append(out, ManagedInstance{
				InstanceID: inst.InstanceId,
				EIPID:      inst.EipAddress.AllocationId,
				PublicIP:   ip,
				Region:     region,
				Status:     inst.Status,
				ExpireAt:   exp,
			})
		}
	}
	return out, nil
}

func (p *AliyunProvider) callECS(ctx context.Context, acc model.CloudAccount, region string, params map[string]string, out any) error {
	endpoint := fmt.Sprintf("https://ecs.%s.aliyuncs.com/", region)
	return p.callRPC(ctx, endpoint, "2014-05-26", acc, params, out)
}

func (p *AliyunProvider) callVPC(ctx context.Context, acc model.CloudAccount, region string, params map[string]string, out any) error {
	endpoint := fmt.Sprintf("https://vpc.%s.aliyuncs.com/", region)
	return p.callRPC(ctx, endpoint, "2016-04-28", acc, params, out)
}

func (p *AliyunProvider) callRPC(ctx context.Context, endpoint, version string, acc model.CloudAccount, params map[string]string, out any) error {
	all := make(map[string]string, len(params)+8)
	for k, v := range params {
		all[k] = v
	}
	all["Format"] = "JSON"
	all["Version"] = version
	all["AccessKeyId"] = acc.AccessKeyID
	all["SignatureMethod"] = "HMAC-SHA1"
	all["Timestamp"] = time.Now().UTC().Format("2006-01-02T15:04:05Z")
	all["SignatureVersion"] = "1.0"
	all["SignatureNonce"] = uuid.NewString()

	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var parts []string
	for _, k := range keys {
		parts = append(parts, aliyunPercentEncode(k)+"="+aliyunPercentEncode(all[k]))
	}
	canonicalQuery := strings.Join(parts, "&")
	stringToSign := "POST&%2F&" + aliyunPercentEncode(canonicalQuery)

	mac := hmac.New(sha1.New, []byte(acc.AccessKeySecret+"&"))
	mac.Write([]byte(stringToSign))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	bodyStr := canonicalQuery + "&Signature=" + aliyunPercentEncode(sig)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(bodyStr))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	httpResp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer httpResp.Body.Close()
	raw, _ := io.ReadAll(httpResp.Body)
	if httpResp.StatusCode >= 300 {
		return fmt.Errorf("aliyun api error (%d): %s", httpResp.StatusCode, string(raw))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode aliyun response: %w", err)
		}
	}
	return nil
}

func aliyunPercentEncode(s string) string {
	esc := url.QueryEscape(s)
	esc = strings.ReplaceAll(esc, "+", "%20")
	esc = strings.ReplaceAll(esc, "*", "%2A")
	esc = strings.ReplaceAll(esc, "%7E", "~")
	return esc
}
