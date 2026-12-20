package cloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"phantomrelay/internal/model"
)

// TencentProvider implements Tencent Cloud CVM, VPC, and Billing API v3 (TC3-HMAC-SHA256).
// Supports automatic Zone / InstanceType / Ubuntu Image / Subnet resolution,
// SPOTPAID (Spot) & POSTPAID_BY_HOUR provisioning, EIP hot swap, SecurityGroup sync,
// Tag-based orphan reaping, and Billing balance verification.
type TencentProvider struct {
	httpClient *http.Client
}

func NewTencentProvider() *TencentProvider {
	return &TencentProvider{
		httpClient: &http.Client{Timeout: 25 * time.Second},
	}
}

func (p *TencentProvider) Type() model.ProviderType {
	return model.ProviderTencent
}

// CheckAccount validates Tencent SecretId/SecretKey via CVM DescribeRegions
// and queries real-time balance via Billing DescribeAccountBalance.
func (p *TencentProvider) CheckAccount(ctx context.Context, acc model.CloudAccount) (*AccountCheckResult, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return &AccountCheckResult{
			OK:       false,
			Provider: string(model.ProviderTencent),
			Message:  "SecretId / SecretKey 不能为空",
		}, nil
	}

	var regResp struct {
		Response struct {
			TotalCount int `json:"TotalCount"`
			RegionSet  []struct {
				Region      string `json:"Region"`
				RegionState string `json:"RegionState"`
			} `json:"RegionSet"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeRegions", "", acc, map[string]any{}, &regResp); err != nil {
		return &AccountCheckResult{
			OK:       false,
			Provider: string(model.ProviderTencent),
			Message:  err.Error(),
		}, nil
	}

	res := &AccountCheckResult{
		OK:           true,
		Provider:     string(model.ProviderTencent),
		Message:      "AK/SK 认证通过，CVM 接口连通正常",
		Currency:     "CNY",
		RegionsCount: len(regResp.Response.RegionSet),
	}

	// Query account balance (units returned by Tencent Billing API are in fen / cents)
	var balResp struct {
		Response struct {
			Balance            float64 `json:"Balance"`
			RealBalance        float64 `json:"RealBalance"`
			CashAccountBalance float64 `json:"CashAccountBalance"`
			FreezeAmount       float64 `json:"FreezeAmount"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "billing", "billing.tencentcloudapi.com", "2018-07-09", "DescribeAccountBalance", "", acc, map[string]any{}, &balResp); err != nil {
		res.BalanceWarning = fmt.Sprintf("余额查询失败（如需查看余额请授予 CAM 策略 DescribeAccountBalance 或 QcloudFinanceBillReadOnlyAccess）: %v", err)
	} else {
		avail := balResp.Response.RealBalance / 100.0
		if avail == 0 && balResp.Response.Balance != 0 {
			avail = balResp.Response.Balance / 100.0
		}
		cash := balResp.Response.CashAccountBalance / 100.0
		freeze := balResp.Response.FreezeAmount / 100.0
		res.AvailableAmount = &avail
		res.CashAmount = &cash
		res.FreezeAmount = &freeze
	}

	return res, nil
}

func isTencentMainlandCN(id, name string) bool {
	switch id {
	case "ap-beijing", "ap-shanghai", "ap-guangzhou", "ap-nanjing", "ap-chengdu", "ap-chongqing",
		"ap-shenzhen-fsi", "ap-shanghai-fsi", "ap-beijing-fsi", "ap-shenzhen", "ap-jinan-ec", "ap-hangzhou-ec", "ap-fuzhou-ec":
		return true
	}
	if strings.Contains(id, "hongkong") || strings.Contains(id, "taipei") {
		return false
	}
	return strings.Contains(name, "华北") || strings.Contains(name, "华东") || strings.Contains(name, "华南") || strings.Contains(name, "西南")
}

// ListRegions queries all available Tencent Cloud CVM regions via DescribeRegions.
func (p *TencentProvider) ListRegions(ctx context.Context, acc model.CloudAccount) ([]RegionInfo, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return nil, fmt.Errorf("请先填写腾讯云 SecretId / SecretKey")
	}
	var regResp struct {
		Response struct {
			RegionSet []struct {
				Region      string `json:"Region"`
				RegionName  string `json:"RegionName"`
				RegionState string `json:"RegionState"`
			} `json:"RegionSet"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeRegions", "", acc, map[string]any{}, &regResp); err != nil {
		return nil, err
	}
	out := make([]RegionInfo, 0, len(regResp.Response.RegionSet))
	for _, r := range regResp.Response.RegionSet {
		if r.Region == "" {
			continue
		}
		if r.RegionState != "" && !strings.EqualFold(r.RegionState, "AVAILABLE") {
			continue
		}
		name := r.RegionName
		if name == "" {
			name = r.Region
		}
		out = append(out, RegionInfo{
			ID:         r.Region,
			Name:       name,
			MainlandCN: isTencentMainlandCN(r.Region, name),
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

// CheckSpotEligibility performs a zero-cost Tencent Cloud preflight (DescribeAccountQuota + RunInstances DryRun)
// to verify whether the account can currently create SPOTPAID (preemptible) instances in the target region.
func (p *TencentProvider) CheckSpotEligibility(ctx context.Context, acc model.CloudAccount, region string) (*SpotCheckResult, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return &SpotCheckResult{
			Supported: false,
			Region:    region,
			Message:   "请先填写腾讯云 SecretId / SecretKey",
		}, nil
	}
	region = strings.TrimSpace(region)
	if region == "" && len(acc.Regions) > 0 {
		region = strings.TrimSpace(acc.Regions[0])
	}
	if region == "" {
		region = "ap-guangzhou"
	}

	res := &SpotCheckResult{
		Region: region,
	}

	// 1. Best-effort DescribeAccountQuota for SpotPaidQuota (zero cost)
	var quotaResp struct {
		Response struct {
			AccountQuotaOverview struct {
				AccountQuota struct {
					SpotPaidQuotaSet []struct {
						TotalQuota     int    `json:"TotalQuota"`
						UsedQuota      int    `json:"UsedQuota"`
						RemainingQuota int    `json:"RemainingQuota"`
						Zone           string `json:"Zone"`
					} `json:"SpotPaidQuotaSet"`
				} `json:"AccountQuota"`
			} `json:"AccountQuotaOverview"`
		} `json:"Response"`
	}
	if qErr := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeAccountQuota", region, acc, map[string]any{
		"QuotaFilterSet": []map[string]any{
			{"Name": "quota-type", "Values": []string{"SpotPaidQuota"}},
		},
	}, &quotaResp); qErr == nil && len(quotaResp.Response.AccountQuotaOverview.AccountQuota.SpotPaidQuotaSet) > 0 {
		q := quotaResp.Response.AccountQuotaOverview.AccountQuota.SpotPaidQuotaSet[0]
		total := q.TotalQuota
		used := q.UsedQuota
		rem := q.RemainingQuota
		if rem == 0 && total > used {
			rem = total - used
		}
		res.TotalQuota = &total
		res.UsedQuota = &used
		res.RemainingQuota = &rem
	}

	// 2. Resolve cheapest sellable SPOTPAID zone & instance type (zero cost)
	zone, instType, err := p.resolveZoneAndInstanceType(ctx, acc, region, "", acc.InstanceType, "SPOTPAID")
	if err != nil {
		res.Supported = false
		res.Message = "当前地域暂无可用抢占机型"
		res.Reason = err.Error()
		return res, nil
	}
	res.InstanceType = instType

	// Query reference spot price (best effort)
	var priceResp struct {
		Response struct {
			InstanceTypeQuotaSet []struct {
				Status string `json:"Status"`
				Price  struct {
					UnitPriceDiscount float64 `json:"UnitPriceDiscount"`
					UnitPrice         float64 `json:"UnitPrice"`
				} `json:"Price"`
			} `json:"InstanceTypeQuotaSet"`
		} `json:"Response"`
	}
	if pErr := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeZoneInstanceConfigInfos", region, acc, map[string]any{
		"Filters": []map[string]any{
			{"Name": "instance-charge-type", "Values": []string{"SPOTPAID"}},
			{"Name": "zone", "Values": []string{zone}},
			{"Name": "instance-type", "Values": []string{instType}},
		},
	}, &priceResp); pErr == nil && len(priceResp.Response.InstanceTypeQuotaSet) > 0 {
		pr := priceResp.Response.InstanceTypeQuotaSet[0].Price.UnitPriceDiscount
		if pr <= 0 {
			pr = priceResp.Response.InstanceTypeQuotaSet[0].Price.UnitPrice
		}
		if pr > 0 {
			res.SpotPrice = &pr
		}
	}

	// 3. Run real zero-cost RunInstances DryRun=true preflight (checks quota, balance threshold, CAM auth, stock)
	imgID := strings.TrimSpace(acc.ImageID)
	if imgID == "" || !strings.HasPrefix(imgID, "img-") {
		if resolvedImg, imgErr := p.resolveUbuntuImage(ctx, acc, region); imgErr == nil {
			imgID = resolvedImg
		}
	}
	vpcID, subnetID := p.findDefaultSubnetInZone(ctx, acc, region, zone)
	payload := map[string]any{
		"DryRun":             true,
		"InstanceChargeType": "SPOTPAID",
		"InstanceMarketOptions": map[string]any{
			"MarketType": "spot",
			"SpotOptions": map[string]any{
				"MaxPrice":         "1.0",
				"SpotInstanceType": "one-time",
			},
		},
		"Placement":     map[string]any{"Zone": zone},
		"InstanceType":  instType,
		"ImageId":       imgID,
		"InstanceCount": 1,
		"SystemDisk": map[string]any{
			"DiskType": "CLOUD_BSSD",
			"DiskSize": 20,
		},
		"InternetAccessible": map[string]any{
			"InternetChargeType":      "TRAFFIC_POSTPAID_BY_HOUR",
			"InternetMaxBandwidthOut": 10,
			"PublicIpAssigned":        true,
		},
	}
	if vpcID != "" && subnetID != "" {
		payload["VirtualPrivateCloud"] = map[string]any{
			"VpcId":    vpcID,
			"SubnetId": subnetID,
		}
	}

	dryErr := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "RunInstances", region, acc, payload, nil)
	if dryErr != nil && (strings.Contains(dryErr.Error(), "InvalidSystemDisk") || strings.Contains(dryErr.Error(), "DiskType")) {
		payload["SystemDisk"] = map[string]any{"DiskType": "CLOUD_PREMIUM", "DiskSize": 20}
		dryErr = p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "RunInstances", region, acc, payload, nil)
	}

	if dryErr == nil || strings.Contains(dryErr.Error(), "DryRunOperation") {
		res.Supported = true
		res.Message = fmt.Sprintf("可开通抢占式实例（%s / %s 预检通过）", region, instType)
		return res, nil
	}

	errText := dryErr.Error()
	res.Supported = false
	switch {
	case strings.Contains(errText, "LimitExceeded.SpotQuota") || strings.Contains(errText, "SpotQuota"):
		res.Message = "不可开通：账号竞价实例配额不足（配额为 0）"
		res.Reason = "请在腾讯云控制台「云服务器 CVM → 配额管理」申请提升竞价实例配额，或保持关闭使用按量计费。"
	case strings.Contains(errText, "InsufficientBalance") || strings.Contains(strings.ToLower(errText), "balance"):
		res.Message = "不可开通：账户余额未达到抢占实例门槛"
		res.Reason = fmt.Sprintf("腾讯云竞价实例通常要求余额 ≥ ¥100，原始提示：%s", errText)
	case strings.Contains(errText, "UnauthorizedOperation") || strings.Contains(errText, "payment"):
		res.Message = "不可开通：子账号缺少支付或创建实例权限"
		res.Reason = errText
	case strings.Contains(errText, "ResourcesSoldOut") || strings.Contains(errText, "SoldOut"):
		res.Message = fmt.Sprintf("当前地域 %s 抢占库存售罄，可切换其他地域重试", region)
		res.Reason = errText
	default:
		res.Message = "抢占式实例预检未通过"
		res.Reason = errText
	}
	return res, nil
}

func (p *TencentProvider) CreateInstance(ctx context.Context, req ProvisionRequest) (*ProvisionResult, error) {
	if req.Account.AccessKeyID == "" || req.Account.AccessKeySecret == "" {
		return nil, fmt.Errorf("tencent secretId / secretKey required")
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
		region = "ap-shanghai"
	}

	bw := req.Account.BandwidthLimitMbps
	if bw <= 0 {
		bw = 10
	}

	chargeType := "POSTPAID_BY_HOUR"
	if req.Account.SpotEnabled {
		chargeType = "SPOTPAID"
	}

	// 1. Parse optional VPC/Subnet from VSwitchID ("vpc-xxx/subnet-xxx" or "subnet-xxx")
	vpcID, subnetID, subnetZone := p.resolveVPCAndSubnet(ctx, req.Account, region, req.Account.VSwitchID)

	// 2. Resolve Zone & InstanceType with real-time SELL stock check
	zone, instanceType, err := p.resolveZoneAndInstanceType(ctx, req.Account, region, subnetZone, req.Account.InstanceType, chargeType)
	if err != nil {
		return nil, err
	}

	// If user didn't pass SubnetID, look up a matching default subnet in the chosen Zone (best-effort)
	if subnetID == "" && zone != "" {
		vpcID, subnetID = p.findDefaultSubnetInZone(ctx, req.Account, region, zone)
	}

	// 3. Resolve ImageId (auto-pick latest Ubuntu 22.04/24.04 public image if empty or non-Tencent format)
	imageID := strings.TrimSpace(req.Account.ImageID)
	if imageID == "" || !strings.HasPrefix(imageID, "img-") {
		resolvedImg, imgErr := p.resolveUbuntuImage(ctx, req.Account, region)
		if imgErr != nil {
			return nil, imgErr
		}
		imageID = resolvedImg
	}

	// 4. Ensure a SecurityGroup exists (auto-create/reuse `phantomrelay-auto-sg` if user left SecurityGroupID blank)
	// and declaratively sync desired ingress CIDRs (IPv4 + optional IPv6) plus full egress.
	desiredCIDRs := req.EffectiveCIDRs()
	sgID := strings.TrimSpace(req.Account.SecurityGroupID)
	if sgID == "" {
		autoSG, sgErr := p.ensureSecurityGroup(ctx, req.Account, region, desiredCIDRs)
		if sgErr != nil {
			return nil, fmt.Errorf("tencent ensureSecurityGroup (%s): %w", region, sgErr)
		}
		sgID = autoSG
	} else if len(desiredCIDRs) > 0 {
		_ = p.SyncSecurityGroupCIDRs(ctx, req.Account, region, desiredCIDRs)
	}

	payload := map[string]any{
		"InstanceChargeType": chargeType,
		"Placement": map[string]any{
			"Zone": zone,
		},
		"InstanceType":  instanceType,
		"ImageId":       imageID,
		"InstanceName":  req.NodeName,
		"InstanceCount": 1,
		"SystemDisk": map[string]any{
			"DiskType": "CLOUD_BSSD",
			"DiskSize": 20,
		},
		"InternetAccessible": map[string]any{
			"InternetChargeType":      "TRAFFIC_POSTPAID_BY_HOUR",
			"InternetMaxBandwidthOut": bw,
			"PublicIpAssigned":        true,
		},
		"UserData": base64.StdEncoding.EncodeToString([]byte(userData)),
		"TagSpecification": []map[string]any{
			{
				"ResourceType": "instance",
				"Tags": []map[string]string{
					{"Key": "managed-by", "Value": "phantomrelay"},
					{"Key": "pool", "Value": req.PoolName},
					{"Key": "expire-at", "Value": strconv.FormatInt(req.AutoReleaseAt.Unix(), 10)},
				},
			},
		},
	}

	if chargeType == "SPOTPAID" {
		payload["InstanceMarketOptions"] = map[string]any{
			"MarketType": "spot",
			"SpotOptions": map[string]any{
				"MaxPrice":         "1.0",
				"SpotInstanceType": "one-time",
			},
		}
	}

	if vpcID != "" && subnetID != "" {
		payload["VirtualPrivateCloud"] = map[string]any{
			"VpcId":    vpcID,
			"SubnetId": subnetID,
		}
	}

	if sgID != "" {
		payload["SecurityGroupIds"] = []string{sgID}
	}

	var resp struct {
		Response struct {
			InstanceIdSet []string `json:"InstanceIdSet"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "RunInstances", region, req.Account, payload, &resp); err != nil {
		// Retry once with CLOUD_PREMIUM if CLOUD_BSSD is unsupported on legacy instance families
		if strings.Contains(err.Error(), "InvalidSystemDisk") || strings.Contains(err.Error(), "DiskType") {
			payload["SystemDisk"] = map[string]any{
				"DiskType": "CLOUD_PREMIUM",
				"DiskSize": 20,
			}
			err = p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "RunInstances", region, req.Account, payload, &resp)
		}
		if err != nil {
			return nil, fmt.Errorf("tencent RunInstances (%s/%s/%s): %w", region, zone, instanceType, err)
		}
	}
	if len(resp.Response.InstanceIdSet) == 0 {
		return nil, fmt.Errorf("tencent RunInstances returned empty InstanceIdSet")
	}
	instanceID := resp.Response.InstanceIdSet[0]

	ip, err := p.waitPublicIP(ctx, req.Account, region, instanceID)
	if err != nil {
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 45*time.Second)
		_ = p.DestroyInstance(rbCtx, req.Account, region, instanceID, "")
		rbCancel()
		return nil, err
	}

	return &ProvisionResult{
		InstanceID: instanceID,
		PublicIP:   ip,
		DialHost:   ip,
		ListenPort: req.ListenPort,
		Region:     region,
		IsSpot:     req.Account.SpotEnabled,
	}, nil
}

func (p *TencentProvider) resolveVPCAndSubnet(ctx context.Context, acc model.CloudAccount, region, raw string) (vpcID, subnetID, zone string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", ""
	}
	if strings.Contains(raw, "/") {
		parts := strings.SplitN(raw, "/", 2)
		vpcID = strings.TrimSpace(parts[0])
		subnetID = strings.TrimSpace(parts[1])
	} else if strings.HasPrefix(raw, "subnet-") {
		subnetID = raw
	} else if strings.HasPrefix(raw, "vpc-") {
		vpcID = raw
	}

	if subnetID != "" {
		var resp struct {
			Response struct {
				SubnetSet []struct {
					VpcId    string `json:"VpcId"`
					SubnetId string `json:"SubnetId"`
					Zone     string `json:"Zone"`
				} `json:"SubnetSet"`
			} `json:"Response"`
		}
		err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DescribeSubnets", region, acc, map[string]any{
			"SubnetIds": []string{subnetID},
		}, &resp)
		if err == nil && len(resp.Response.SubnetSet) > 0 {
			s := resp.Response.SubnetSet[0]
			if vpcID == "" {
				vpcID = s.VpcId
			}
			zone = s.Zone
		}
	}
	return vpcID, subnetID, zone
}

func (p *TencentProvider) findDefaultSubnetInZone(ctx context.Context, acc model.CloudAccount, region, zone string) (vpcID, subnetID string) {
	var resp struct {
		Response struct {
			SubnetSet []struct {
				VpcId     string `json:"VpcId"`
				SubnetId  string `json:"SubnetId"`
				IsDefault bool   `json:"IsDefault"`
			} `json:"SubnetSet"`
		} `json:"Response"`
	}
	err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DescribeSubnets", region, acc, map[string]any{
		"Filters": []map[string]any{
			{"Name": "zone", "Values": []string{zone}},
		},
		"Limit": "20",
	}, &resp)
	if err != nil || len(resp.Response.SubnetSet) == 0 {
		return "", ""
	}
	for _, s := range resp.Response.SubnetSet {
		if s.IsDefault {
			return s.VpcId, s.SubnetId
		}
	}
	return resp.Response.SubnetSet[0].VpcId, resp.Response.SubnetSet[0].SubnetId
}

func (p *TencentProvider) resolveZoneAndInstanceType(ctx context.Context, acc model.CloudAccount, region, preferredZone, preferredType, chargeType string) (string, string, error) {
	// Ignore Aliyun-style instance types accidentally left in form
	preferredType = strings.TrimSpace(preferredType)
	if strings.HasPrefix(preferredType, "ecs.") {
		preferredType = ""
	}

	filters := []map[string]any{
		{"Name": "instance-charge-type", "Values": []string{chargeType}},
	}
	if preferredZone != "" {
		filters = append(filters, map[string]any{"Name": "zone", "Values": []string{preferredZone}})
	}
	if preferredType != "" {
		filters = append(filters, map[string]any{"Name": "instance-type", "Values": []string{preferredType}})
	}

	type quotaItem struct {
		Zone         string `json:"Zone"`
		InstanceType string `json:"InstanceType"`
		Status       string `json:"Status"`
		Cpu          int    `json:"Cpu"`
		Memory       int    `json:"Memory"`
		Price        struct {
			UnitPriceDiscount float64 `json:"UnitPriceDiscount"`
			UnitPrice         float64 `json:"UnitPrice"`
		} `json:"Price"`
	}
	var resp struct {
		Response struct {
			InstanceTypeQuotaSet []quotaItem `json:"InstanceTypeQuotaSet"`
		} `json:"Response"`
	}
	err := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeZoneInstanceConfigInfos", region, acc, map[string]any{
		"Filters": filters,
	}, &resp)
	if err == nil {
		var sellable []quotaItem
		for _, item := range resp.Response.InstanceTypeQuotaSet {
			if item.Status == "SELL" && item.Cpu > 0 && item.Cpu <= 4 && item.Memory <= 8 {
				sellable = append(sellable, item)
			}
		}
		if len(sellable) == 0 {
			for _, item := range resp.Response.InstanceTypeQuotaSet {
				if item.Status == "SELL" {
					sellable = append(sellable, item)
				}
			}
		}
		if len(sellable) > 0 {
			sort.Slice(sellable, func(i, j int) bool {
				pi := sellable[i].Price.UnitPriceDiscount
				if pi <= 0 {
					pi = sellable[i].Price.UnitPrice
				}
				pj := sellable[j].Price.UnitPriceDiscount
				if pj <= 0 {
					pj = sellable[j].Price.UnitPrice
				}
				if pi > 0 && pj > 0 && pi != pj {
					return pi < pj
				}
				if sellable[i].Cpu != sellable[j].Cpu {
					return sellable[i].Cpu < sellable[j].Cpu
				}
				return sellable[i].Memory < sellable[j].Memory
			})
			return sellable[0].Zone, sellable[0].InstanceType, nil
		}
	}

	// Fallback: query available zones and pick defaults
	if preferredZone == "" {
		var zResp struct {
			Response struct {
				ZoneSet []struct {
					Zone      string `json:"Zone"`
					ZoneState string `json:"ZoneState"`
				} `json:"ZoneSet"`
			} `json:"Response"`
		}
		if zErr := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeZones", region, acc, map[string]any{}, &zResp); zErr == nil {
			for _, z := range zResp.Response.ZoneSet {
				if z.ZoneState == "AVAILABLE" {
					preferredZone = z.Zone
					break
				}
			}
		}
	}
	if preferredZone == "" {
		preferredZone = region + "-2"
	}
	if preferredType == "" {
		preferredType = "S5.SMALL1"
	}
	return preferredZone, preferredType, nil
}

func (p *TencentProvider) resolveUbuntuImage(ctx context.Context, acc model.CloudAccount, region string) (string, error) {
	var resp struct {
		Response struct {
			ImageSet []struct {
				ImageId   string `json:"ImageId"`
				ImageName string `json:"ImageName"`
				OsName    string `json:"OsName"`
			} `json:"ImageSet"`
		} `json:"Response"`
	}
	err := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeImages", region, acc, map[string]any{
		"Filters": []map[string]any{
			{"Name": "image-type", "Values": []string{"PUBLIC_IMAGE"}},
			{"Name": "platform", "Values": []string{"Ubuntu"}},
		},
		"Limit": 50,
	}, &resp)
	if err != nil {
		return "", fmt.Errorf("tencent DescribeImages: %w", err)
	}

	// Prefer Ubuntu 22.04 64-bit, then 24.04, then any 64-bit Ubuntu
	for _, keyword := range []string{"22.04", "24.04", "20.04", "Ubuntu"} {
		for _, img := range resp.Response.ImageSet {
			name := img.ImageName + " " + img.OsName
			if strings.Contains(name, keyword) && strings.Contains(name, "64") && !strings.Contains(strings.ToLower(name), "arm") {
				return img.ImageId, nil
			}
		}
	}
	if len(resp.Response.ImageSet) > 0 {
		return resp.Response.ImageSet[0].ImageId, nil
	}
	return "", fmt.Errorf("no available Ubuntu public image found in tencent region %s", region)
}

func (p *TencentProvider) waitPublicIP(ctx context.Context, acc model.CloudAccount, region, instanceID string) (string, error) {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var resp struct {
			Response struct {
				InstanceSet []struct {
					PublicIpAddresses []string `json:"PublicIpAddresses"`
				} `json:"InstanceSet"`
			} `json:"Response"`
		}
		err := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeInstances", region, acc, map[string]any{
			"InstanceIds": []string{instanceID},
		}, &resp)
		if err == nil && len(resp.Response.InstanceSet) > 0 && len(resp.Response.InstanceSet[0].PublicIpAddresses) > 0 {
			return resp.Response.InstanceSet[0].PublicIpAddresses[0], nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return "", fmt.Errorf("timeout waiting for tencent instance %s public IP", instanceID)
}

func (p *TencentProvider) findInstanceEIPs(ctx context.Context, acc model.CloudAccount, region, instanceID string) []string {
	if instanceID == "" {
		return nil
	}
	var addrResp struct {
		Response struct {
			AddressSet []struct {
				AddressId string `json:"AddressId"`
			} `json:"AddressSet"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DescribeAddresses", region, acc, map[string]any{
		"Filters": []map[string]any{
			{"Name": "instance-id", "Values": []string{instanceID}},
		},
	}, &addrResp); err != nil {
		return nil
	}
	var ids []string
	for _, a := range addrResp.Response.AddressSet {
		if a.AddressId != "" {
			ids = append(ids, a.AddressId)
		}
	}
	return ids
}

// disassociateAndReleaseEIP unbinds a Tencent EIP and polls until the async unbind
// completes (status UNBIND) before calling ReleaseAddresses so no idle EIP is leaked.
func (p *TencentProvider) disassociateAndReleaseEIP(ctx context.Context, acc model.CloudAccount, region, eipID string) error {
	if eipID == "" {
		return nil
	}
	_ = p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DisassociateAddress", region, acc, map[string]any{
		"AddressId": eipID,
	}, nil)

	deadline := time.Now().Add(35 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		var desc struct {
			Response struct {
				AddressSet []struct {
					AddressId     string `json:"AddressId"`
					AddressStatus string `json:"AddressStatus"`
				} `json:"AddressSet"`
			} `json:"Response"`
		}
		if dErr := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DescribeAddresses", region, acc, map[string]any{
			"AddressIds": []string{eipID},
		}, &desc); dErr == nil {
			if len(desc.Response.AddressSet) == 0 {
				return nil // already released
			}
			st := desc.Response.AddressSet[0].AddressStatus
			switch st {
			case "UNBIND":
				if rErr := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "ReleaseAddresses", region, acc, map[string]any{
					"AddressIds": []string{eipID},
				}, nil); rErr == nil {
					return nil
				} else {
					lastErr = rErr
				}
			case "BIND":
				// Re-issue DisassociateAddress in case the first call ran while BINDING/CREATING
				_ = p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DisassociateAddress", region, acc, map[string]any{
					"AddressId": eipID,
				}, nil)
			}
		} else {
			// Fallback: try direct release in case DescribeAddresses failed transiently
			if rErr := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "ReleaseAddresses", region, acc, map[string]any{
				"AddressIds": []string{eipID},
			}, nil); rErr == nil {
				return nil
			} else {
				lastErr = rErr
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return lastErr
}

// waitEIPReady polls DescribeAddresses until a freshly allocated Tencent EIP
// transitions from CREATING to UNBIND so AssociateAddress never fails with AddressStatusNotPermit.
func (p *TencentProvider) waitEIPReady(ctx context.Context, acc model.CloudAccount, region, eipID string) error {
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		var desc struct {
			Response struct {
				AddressSet []struct {
					AddressId     string `json:"AddressId"`
					AddressStatus string `json:"AddressStatus"`
				} `json:"AddressSet"`
			} `json:"Response"`
		}
		if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DescribeAddresses", region, acc, map[string]any{
			"AddressIds": []string{eipID},
		}, &desc); err == nil && len(desc.Response.AddressSet) > 0 {
			st := desc.Response.AddressSet[0].AddressStatus
			if st == "UNBIND" {
				return nil
			}
			if st != "CREATING" && st != "UNBINDING" {
				return fmt.Errorf("tencent EIP %s unexpected status %q", eipID, st)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
	return fmt.Errorf("timeout waiting for tencent EIP %s to become UNBIND", eipID)
}

func (p *TencentProvider) DestroyInstance(ctx context.Context, acc model.CloudAccount, region, instanceID, eipID string) error {
	// Collect explicit eipID plus any EIPs still attached to this instance on Tencent Cloud
	eipSet := make(map[string]struct{})
	if eipID != "" {
		eipSet[eipID] = struct{}{}
	}
	for _, id := range p.findInstanceEIPs(ctx, acc, region, instanceID) {
		eipSet[id] = struct{}{}
	}
	for id := range eipSet {
		_ = p.disassociateAndReleaseEIP(ctx, acc, region, id)
	}
	if instanceID == "" {
		return nil
	}
	return p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "TerminateInstances", region, acc, map[string]any{
		"InstanceIds": []string{instanceID},
	}, nil)
}

func (p *TencentProvider) SwapEIP(ctx context.Context, acc model.CloudAccount, node model.Node) (string, string, int, error) {
	oldEIPID := node.EIPAllocationID
	// Check if instance already has an attached EIP before calling TransformAddress
	if oldEIPID == "" && node.InstanceID != "" {
		if existing := p.findInstanceEIPs(ctx, acc, node.Region, node.InstanceID); len(existing) > 0 {
			oldEIPID = existing[0]
		}
	}
	// If the CVM currently uses an instance-bound normal public IP (no EIPAllocationID),
	// transform it into an EIP first so Disassociate/AssociateAddress succeeds.
	if oldEIPID == "" && node.InstanceID != "" {
		if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "TransformAddress", node.Region, acc, map[string]any{
			"InstanceId": node.InstanceID,
		}, nil); err != nil {
			// Ignore InstanceHasNoWanIP: CVM already has no public IP, proceed to allocate & bind a fresh EIP
			if !strings.Contains(err.Error(), "InstanceHasNoWanIP") {
				return "", "", 0, fmt.Errorf("tencent TransformAddress: %w", err)
			}
		} else {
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
		_ = p.disassociateAndReleaseEIP(ctx, acc, node.Region, oldEIPID)
	}
	var allocResp struct {
		Response struct {
			AddressSet []string `json:"AddressSet"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "AllocateAddresses", node.Region, acc, map[string]any{
		"AddressCount":       1,
		"InternetChargeType": "TRAFFIC_POSTPAID_BY_HOUR",
		"Tags": []map[string]string{
			{"Key": "managed-by", "Value": "phantomrelay"},
		},
	}, &allocResp); err != nil {
		return "", "", 0, err
	}
	if len(allocResp.Response.AddressSet) == 0 {
		return "", "", 0, fmt.Errorf("tencent AllocateAddresses returned empty set")
	}
	eipID := allocResp.Response.AddressSet[0]

	// Wait for the newly allocated EIP to transition from CREATING -> UNBIND
	if err := p.waitEIPReady(ctx, acc, node.Region, eipID); err != nil {
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 35*time.Second)
		_ = p.disassociateAndReleaseEIP(rbCtx, acc, node.Region, eipID)
		rbCancel()
		return "", "", 0, err
	}

	if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "AssociateAddress", node.Region, acc, map[string]any{
		"AddressId":  eipID,
		"InstanceId": node.InstanceID,
	}, nil); err != nil {
		// Rollback newly allocated EIP with a fresh context so an expiring swapCtx never leaks it
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 35*time.Second)
		_ = p.disassociateAndReleaseEIP(rbCtx, acc, node.Region, eipID)
		rbCancel()
		return "", "", 0, err
	}
	ip, err := p.waitPublicIP(ctx, acc, node.Region, node.InstanceID)
	return ip, eipID, node.ListenPort, err
}

// ReapOrphanEIPs sweeps unattached (UNBIND) Tencent EIPs tagged managed-by=phantomrelay
// that are older than 2 minutes, guaranteeing zero idle EIP billing leaks.
func (p *TencentProvider) ReapOrphanEIPs(ctx context.Context, acc model.CloudAccount) (int, error) {
	reaped := 0
	regions := acc.Regions
	if len(regions) == 0 {
		regions = []string{"ap-shanghai", "ap-guangzhou"}
	}
	now := time.Now()
	for _, region := range regions {
		var resp struct {
			Response struct {
				AddressSet []struct {
					AddressId     string `json:"AddressId"`
					AddressStatus string `json:"AddressStatus"`
					CreatedTime   string `json:"CreatedTime"`
				} `json:"AddressSet"`
			} `json:"Response"`
		}
		if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DescribeAddresses", region, acc, map[string]any{
			"Filters": []map[string]any{
				{"Name": "address-status", "Values": []string{"UNBIND"}},
				{"Name": "tag:managed-by", "Values": []string{"phantomrelay"}},
			},
			"Limit": 100,
		}, &resp); err != nil {
			continue
		}
		var toRelease []string
		for _, a := range resp.Response.AddressSet {
			if a.AddressId == "" || a.AddressStatus != "UNBIND" {
				continue
			}
			// Grace period: skip freshly allocated EIPs (< 2m) that may be mid-SwapEIP
			if created, err := time.Parse(time.RFC3339, a.CreatedTime); err == nil && now.Sub(created) < 2*time.Minute {
				continue
			}
			toRelease = append(toRelease, a.AddressId)
		}
		if len(toRelease) > 0 {
			if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "ReleaseAddresses", region, acc, map[string]any{
				"AddressIds": toRelease,
			}, nil); err == nil {
				reaped += len(toRelease)
			}
		}
	}
	return reaped, nil
}

func (p *TencentProvider) RenewLease(ctx context.Context, acc model.CloudAccount, region, instanceID string, newReleaseAt time.Time) error {
	if instanceID == "" {
		return nil
	}
	if region == "" && len(acc.Regions) > 0 {
		region = acc.Regions[0]
	}
	if region == "" {
		region = "ap-shanghai"
	}
	// Best-effort update cloud `expire-at` tag via Tencent Tag API so Reaper & cross-restart audits
	// observe the extended lease. If CAM sub-account lacks tag:ModifyResourceTags, fall back cleanly
	// without failing lease renewal (local Reaper also honors tracked AutoReleaseAt).
	resourceQCS := fmt.Sprintf("qcs::cvm:%s:uin/:instance/%s", region, instanceID)
	err := p.callTC3(ctx, "tag", "tag.tencentcloudapi.com", "2018-08-13", "ModifyResourceTags", "", acc, map[string]any{
		"Resource": resourceQCS,
		"ReplaceTags": []map[string]string{
			{"TagKey": "expire-at", "TagValue": strconv.FormatInt(newReleaseAt.Unix(), 10)},
		},
	}, nil)
	if err != nil && (strings.Contains(err.Error(), "UnauthorizedOperation") || strings.Contains(err.Error(), "AuthFailure")) {
		return nil
	}
	return err
}

func (p *TencentProvider) ensureSecurityGroup(ctx context.Context, acc model.CloudAccount, region string, desiredCIDRs []string) (string, error) {
	var descResp struct {
		Response struct {
			SecurityGroupSet []struct {
				SecurityGroupId   string `json:"SecurityGroupId"`
				SecurityGroupName string `json:"SecurityGroupName"`
			} `json:"SecurityGroupSet"`
		} `json:"Response"`
	}
	sgID := ""
	if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DescribeSecurityGroups", region, acc, map[string]any{
		"Filters": []map[string]any{
			{"Name": "security-group-name", "Values": []string{ManagedSGName}},
		},
	}, &descResp); err == nil {
		for _, sg := range descResp.Response.SecurityGroupSet {
			if sg.SecurityGroupName == ManagedSGName {
				sgID = sg.SecurityGroupId
				break
			}
		}
	}

	if sgID == "" {
		var createResp struct {
			Response struct {
				SecurityGroup struct {
					SecurityGroupId string `json:"SecurityGroupId"`
				} `json:"SecurityGroup"`
			} `json:"Response"`
		}
		if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "CreateSecurityGroup", region, acc, map[string]any{
			"GroupName":        ManagedSGName,
			"GroupDescription": "Auto-managed by PhantomRelay (locks ingress to local gateway CIDRs + full egress)",
		}, &createResp); err != nil {
			return "", err
		}
		sgID = createResp.Response.SecurityGroup.SecurityGroupId
	}
	if sgID == "" {
		return "", fmt.Errorf("failed to resolve tencent security group")
	}

	if len(desiredCIDRs) == 0 {
		desiredCIDRs = []string{"0.0.0.0/0"}
	}
	if err := p.syncSecurityGroupPolicies(ctx, acc, region, sgID, desiredCIDRs, true); err != nil {
		return "", err
	}
	return sgID, nil
}

func (p *TencentProvider) syncSecurityGroupPolicies(ctx context.Context, acc model.CloudAccount, region, sgID string, desiredCIDRs []string, ensureEgress bool) error {
	v4List, v6List := SplitCIDRsByFamily(desiredCIDRs)
	if len(v4List) == 0 && len(v6List) == 0 {
		return nil
	}
	desiredV4 := make(map[string]struct{}, len(v4List))
	for _, c := range v4List {
		desiredV4[c] = struct{}{}
	}
	desiredV6 := make(map[string]struct{}, len(v6List))
	for _, c := range v6List {
		desiredV6[c] = struct{}{}
	}

	hasEgressV4 := false
	hasEgressV6 := false
	existingManagedV4 := make(map[string]struct{})
	existingManagedV6 := make(map[string]struct{})
	existingAnyV4 := make(map[string]struct{})
	existingAnyV6 := make(map[string]struct{})

	var polResp struct {
		Response struct {
			SecurityGroupPolicySet struct {
				Egress []struct {
					Protocol      string `json:"Protocol"`
					Port          string `json:"Port"`
					CidrBlock     string `json:"CidrBlock"`
					Ipv6CidrBlock string `json:"Ipv6CidrBlock"`
					Action        string `json:"Action"`
				} `json:"Egress"`
				Ingress []struct {
					Protocol          string `json:"Protocol"`
					Port              string `json:"Port"`
					CidrBlock         string `json:"CidrBlock"`
					Ipv6CidrBlock     string `json:"Ipv6CidrBlock"`
					Action            string `json:"Action"`
					PolicyDescription string `json:"PolicyDescription"`
				} `json:"Ingress"`
			} `json:"SecurityGroupPolicySet"`
		} `json:"Response"`
	}
	describedOK := false
	if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DescribeSecurityGroupPolicies", region, acc, map[string]any{
		"SecurityGroupId": sgID,
	}, &polResp); err == nil {
		describedOK = true
		for _, r := range polResp.Response.SecurityGroupPolicySet.Egress {
			if strings.EqualFold(r.Action, "ACCEPT") && strings.EqualFold(r.Protocol, "ALL") {
				if r.CidrBlock == "0.0.0.0/0" {
					hasEgressV4 = true
				}
				if r.Ipv6CidrBlock == "::/0" {
					hasEgressV6 = true
				}
			}
		}
		for _, r := range polResp.Response.SecurityGroupPolicySet.Ingress {
			if !strings.EqualFold(r.Action, "ACCEPT") || !strings.EqualFold(r.Protocol, "ALL") {
				continue
			}
			if c, isV6, ok := NormalizeIngressCIDR(r.CidrBlock); ok && !isV6 {
				existingAnyV4[c] = struct{}{}
				if r.PolicyDescription == ManagedSGDescription {
					existingManagedV4[c] = struct{}{}
				}
			}
			if c, isV6, ok := NormalizeIngressCIDR(r.Ipv6CidrBlock); ok && isV6 {
				existingAnyV6[c] = struct{}{}
				if r.PolicyDescription == ManagedSGDescription {
					existingManagedV6[c] = struct{}{}
				}
			}
		}
	}

	// Tencent Cloud CreateSecurityGroupPolicies forbids passing Ingress and Egress in the same request.
	if ensureEgress {
		var egressToAdd []map[string]any
		if !hasEgressV4 {
			egressToAdd = append(egressToAdd, map[string]any{
				"PolicyIndex":       0,
				"Protocol":          "ALL",
				"Port":              "ALL",
				"CidrBlock":         "0.0.0.0/0",
				"Action":            "ACCEPT",
				"PolicyDescription": "phantomrelay-egress-all",
			})
		}
		if len(v6List) > 0 && !hasEgressV6 {
			egressToAdd = append(egressToAdd, map[string]any{
				"PolicyIndex":       0,
				"Protocol":          "ALL",
				"Port":              "ALL",
				"Ipv6CidrBlock":     "::/0",
				"Action":            "ACCEPT",
				"PolicyDescription": "phantomrelay-egress-all-v6",
			})
		}
		if len(egressToAdd) > 0 {
			if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "CreateSecurityGroupPolicies", region, acc, map[string]any{
				"SecurityGroupId": sgID,
				"SecurityGroupPolicySet": map[string]any{
					"Egress": egressToAdd,
				},
			}, nil); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate") && !strings.Contains(err.Error(), "already exists") {
				return fmt.Errorf("tencent sg egress rule (%s): %w", sgID, err)
			}
		}
	}

	// 1. Add missing ingress rules first (zero-downtime during IP switch)
	var ingressToAdd []map[string]any
	for _, c := range v4List {
		if _, exists := existingAnyV4[c]; !exists {
			ingressToAdd = append(ingressToAdd, map[string]any{
				"PolicyIndex":       0,
				"Protocol":          "ALL",
				"Port":              "ALL",
				"CidrBlock":         c,
				"Action":            "ACCEPT",
				"PolicyDescription": ManagedSGDescription,
			})
		}
	}
	for _, c := range v6List {
		if _, exists := existingAnyV6[c]; !exists {
			ingressToAdd = append(ingressToAdd, map[string]any{
				"PolicyIndex":       0,
				"Protocol":          "ALL",
				"Port":              "ALL",
				"Ipv6CidrBlock":     c,
				"Action":            "ACCEPT",
				"PolicyDescription": ManagedSGDescription,
			})
		}
	}
	if len(ingressToAdd) > 0 {
		if err := p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "CreateSecurityGroupPolicies", region, acc, map[string]any{
			"SecurityGroupId": sgID,
			"SecurityGroupPolicySet": map[string]any{
				"Ingress": ingressToAdd,
			},
		}, nil); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate") && !strings.Contains(err.Error(), "already exists") {
			return fmt.Errorf("tencent sg ingress rule (%s): %w", sgID, err)
		}
	}

	// 2. Delete stale PhantomRelay-managed ingress rules only (never touch user-owned rules)
	if describedOK {
		var ingressToDel []map[string]any
		for c := range existingManagedV4 {
			if _, want := desiredV4[c]; !want {
				ingressToDel = append(ingressToDel, map[string]any{
					"Protocol":          "ALL",
					"Port":              "ALL",
					"CidrBlock":         c,
					"Action":            "ACCEPT",
					"PolicyDescription": ManagedSGDescription,
				})
			}
		}
		for c := range existingManagedV6 {
			if _, want := desiredV6[c]; !want {
				ingressToDel = append(ingressToDel, map[string]any{
					"Protocol":          "ALL",
					"Port":              "ALL",
					"Ipv6CidrBlock":     c,
					"Action":            "ACCEPT",
					"PolicyDescription": ManagedSGDescription,
				})
			}
		}
		if len(ingressToDel) > 0 {
			_ = p.callTC3(ctx, "vpc", "vpc.tencentcloudapi.com", "2017-03-12", "DeleteSecurityGroupPolicies", region, acc, map[string]any{
				"SecurityGroupId": sgID,
				"SecurityGroupPolicySet": map[string]any{
					"Ingress": ingressToDel,
				},
			}, nil)
		}
	}
	return nil
}

// SyncSecurityGroupCIDRs declaratively aligns PhantomRelay-managed ingress rules (IPv4 + IPv6)
// in the configured or auto-managed Tencent SecurityGroup, cleaning up stale managed rules.
func (p *TencentProvider) SyncSecurityGroupCIDRs(ctx context.Context, acc model.CloudAccount, region string, desiredCIDRs []string) error {
	if len(desiredCIDRs) == 0 {
		return nil
	}
	if region == "" && len(acc.Regions) > 0 {
		region = acc.Regions[0]
	}
	if region == "" {
		region = "ap-shanghai"
	}
	sgID := strings.TrimSpace(acc.SecurityGroupID)
	if sgID == "" {
		_, err := p.ensureSecurityGroup(ctx, acc, region, desiredCIDRs)
		return err
	}
	return p.syncSecurityGroupPolicies(ctx, acc, region, sgID, desiredCIDRs, false)
}

func (p *TencentProvider) SyncSecurityGroup(ctx context.Context, acc model.CloudAccount, region, oldIP, newIP string) error {
	newCIDR, _, ok := NormalizeIngressCIDR(newIP)
	if !ok {
		return nil
	}
	return p.SyncSecurityGroupCIDRs(ctx, acc, region, []string{newCIDR})
}

func (p *TencentProvider) ListManagedInstances(ctx context.Context, acc model.CloudAccount) ([]ManagedInstance, error) {
	if acc.AccessKeyID == "" || acc.AccessKeySecret == "" {
		return nil, nil
	}
	var list []ManagedInstance
	for _, region := range acc.Regions {
		var resp struct {
			Response struct {
				InstanceSet []struct {
					InstanceId        string   `json:"InstanceId"`
					InstanceState     string   `json:"InstanceState"`
					CreatedTime       string   `json:"CreatedTime"`
					PublicIpAddresses []string `json:"PublicIpAddresses"`
					Tags              []struct {
						Key   string `json:"Key"`
						Value string `json:"Value"`
					} `json:"Tags"`
				} `json:"InstanceSet"`
			} `json:"Response"`
		}
		err := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "DescribeInstances", region, acc, map[string]any{
			"Filters": []map[string]any{
				{"Name": "tag:managed-by", "Values": []string{"phantomrelay"}},
			},
			"Limit": 100,
		}, &resp)
		if err != nil {
			continue
		}
		for _, inst := range resp.Response.InstanceSet {
			if inst.InstanceState == "TERMINATING" || inst.InstanceState == "SHUTDOWN" {
				continue
			}
			ip := ""
			if len(inst.PublicIpAddresses) > 0 {
				ip = inst.PublicIpAddresses[0]
			}
			var createdAt time.Time
			if inst.CreatedTime != "" {
				if parsed, err := time.Parse(time.RFC3339, inst.CreatedTime); err == nil {
					createdAt = parsed
				}
			}
			var exp time.Time
			for _, t := range inst.Tags {
				if t.Key == "expire-at" {
					if unix, err := strconv.ParseInt(t.Value, 10, 64); err == nil {
						exp = time.Unix(unix, 0)
					}
				}
			}
			list = append(list, ManagedInstance{
				InstanceID: inst.InstanceId,
				PublicIP:   ip,
				Region:     region,
				Status:     inst.InstanceState,
				CreatedAt:  createdAt,
				ExpireAt:   exp,
			})
		}
	}
	return list, nil
}

func (p *TencentProvider) callTC3(ctx context.Context, service, host, version, action, region string, acc model.CloudAccount, payload any, out any) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	ts := strconv.FormatInt(now.Unix(), 10)
	date := now.Format("2006-01-02")

	hashedPayload := sha256Hex(bodyBytes)
	canonicalHeaders := fmt.Sprintf("content-type:application/json; charset=utf-8\nhost:%s\n", host)
	signedHeaders := "content-type;host"
	canonicalRequest := fmt.Sprintf("POST\n/\n\n%s\n%s\n%s", canonicalHeaders, signedHeaders, hashedPayload)

	credentialScope := fmt.Sprintf("%s/%s/tc3_request", date, service)
	stringToSign := fmt.Sprintf("TC3-HMAC-SHA256\n%s\n%s\n%s", ts, credentialScope, sha256Hex([]byte(canonicalRequest)))

	secretDate := hmacSHA256([]byte("TC3"+acc.AccessKeySecret), []byte(date))
	secretService := hmacSHA256(secretDate, []byte(service))
	secretSigning := hmacSHA256(secretService, []byte("tc3_request"))
	signature := hex.EncodeToString(hmacSHA256(secretSigning, []byte(stringToSign)))

	authHeader := fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		acc.AccessKeyID, credentialScope, signedHeaders, signature)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Host", host)
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", version)
	req.Header.Set("X-TC-Timestamp", ts)
	if region != "" {
		req.Header.Set("X-TC-Region", region)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("tencent api error (%d): %s", resp.StatusCode, string(raw))
	}

	// Tencent Cloud returns API errors inside HTTP 200 JSON under Response.Error
	var errEnv struct {
		Response struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if json.Unmarshal(raw, &errEnv) == nil && errEnv.Response.Error != nil {
		return fmt.Errorf("%s: %s", errEnv.Response.Error.Code, errEnv.Response.Error.Message)
	}

	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}
