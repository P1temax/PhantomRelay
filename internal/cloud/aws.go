package cloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"phantomrelay/internal/model"
)

// AWSProvider implements Amazon Web Services EC2 & STS OpenAPI using pure-Go AWS Signature v4
// (AWS4-HMAC-SHA256) with zero external SDK dependencies.
// Supports:
//   - Account verification via STS GetCallerIdentity + EC2 DescribeRegions
//   - Dynamic enabled-region discovery (RegionLister)
//   - Zero-cost Spot preflight via DescribeSpotPriceHistory + RunInstances DryRun=true (SpotChecker)
//   - Zero-config Ubuntu 22.04 Canonical AMI resolution, default VPC/Subnet & auto SecurityGroup
//   - Spot & On-Demand provisioning, <5s VPC EIP hot-swap, Tag-based orphan reaping, and /32 SG sync
type AWSProvider struct {
	httpClient      *http.Client
	ipv4ProbeClient *http.Client
	endpointGen     func(service, region string) string // optional test hook for mock servers
}

func NewAWSProvider() *AWSProvider {
	return &AWSProvider{
		httpClient:      &http.Client{Timeout: 25 * time.Second},
		ipv4ProbeClient: NewFamilyHTTPClient("tcp4", 3*time.Second),
	}
}

func (p *AWSProvider) Type() model.ProviderType {
	return model.ProviderAWS
}

func (p *AWSProvider) endpointFor(service, region string) (endpoint, host, signRegion string) {
	if p.endpointGen != nil {
		ep := p.endpointGen(service, region)
		u, err := url.Parse(ep)
		h := ""
		if err == nil {
			h = u.Host
		}
		sr := region
		if sr == "" {
			sr = "us-east-1"
		}
		return ep, h, sr
	}
	if service == "sts" {
		if strings.HasPrefix(region, "cn-") {
			return "https://sts." + region + ".amazonaws.com.cn/", "sts." + region + ".amazonaws.com.cn", region
		}
		return "https://sts.amazonaws.com/", "sts.amazonaws.com", "us-east-1"
	}
	if region == "" {
		region = "us-east-1"
	}
	if strings.HasPrefix(region, "cn-") {
		h := fmt.Sprintf("%s.%s.amazonaws.com.cn", service, region)
		return "https://" + h + "/", h, region
	}
	h := fmt.Sprintf("%s.%s.amazonaws.com", service, region)
	return "https://" + h + "/", h, region
}

// CheckAccount validates AWS Access Key ID / Secret Access Key via STS GetCallerIdentity
// and verifies EC2 DescribeRegions connectivity (both 100% free APIs).
func (p *AWSProvider) CheckAccount(ctx context.Context, acc model.CloudAccount) (*AccountCheckResult, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return &AccountCheckResult{
			OK:       false,
			Provider: string(model.ProviderAWS),
			Message:  "Access Key ID / Secret Access Key 不能为空",
		}, nil
	}

	probeRegion := firstRegionOrDefault(acc.Regions, "us-east-1")
	var stsResp struct {
		Account string `xml:"GetCallerIdentityResult>Account"`
		Arn     string `xml:"GetCallerIdentityResult>Arn"`
	}
	if err := p.callQuery(ctx, "sts", probeRegion, "2011-06-15", "GetCallerIdentity", acc, nil, &stsResp); err != nil {
		return &AccountCheckResult{
			OK:       false,
			Provider: string(model.ProviderAWS),
			Message:  err.Error(),
		}, nil
	}

	regions, regErr := p.ListRegions(ctx, acc)
	if regErr != nil {
		return &AccountCheckResult{
			OK:       false,
			Provider: string(model.ProviderAWS),
			Message:  fmt.Sprintf("STS 身份校验通过 (Account %s)，但 EC2 DescribeRegions 失败: %v", stsResp.Account, regErr),
		}, nil
	}

	msg := "AK/SK 认证通过，EC2 接口连通正常"
	if stsResp.Account != "" {
		msg = fmt.Sprintf("AK/SK 认证通过 (Account %s)，EC2 接口连通正常", stsResp.Account)
	}
	return &AccountCheckResult{
		OK:           true,
		Provider:     string(model.ProviderAWS),
		Message:      msg,
		Currency:     "USD",
		RegionsCount: len(regions),
	}, nil
}

var awsRegionNames = map[string]string{
	"ap-east-1":      "亚太(香港)",
	"ap-northeast-1": "亚太(东京)",
	"ap-northeast-2": "亚太(首尔)",
	"ap-northeast-3": "亚太(大阪)",
	"ap-southeast-1": "亚太(新加坡)",
	"ap-southeast-2": "亚太(悉尼)",
	"ap-southeast-3": "亚太(雅加达)",
	"ap-southeast-4": "亚太(墨尔本)",
	"ap-southeast-5": "亚太(马来西亚)",
	"ap-southeast-7": "亚太(泰国)",
	"ap-south-1":     "亚太(孟买)",
	"ap-south-2":     "亚太(海得拉巴)",
	"us-east-1":      "美东(弗吉尼亚)",
	"us-east-2":      "美东(俄亥俄)",
	"us-west-1":      "美西(加利福尼亚)",
	"us-west-2":      "美西(俄勒冈)",
	"eu-central-1":   "欧洲(法兰克福)",
	"eu-central-2":   "欧洲(苏黎世)",
	"eu-west-1":      "欧洲(爱尔兰)",
	"eu-west-2":      "欧洲(伦敦)",
	"eu-west-3":      "欧洲(巴黎)",
	"eu-north-1":     "欧洲(斯德哥尔摩)",
	"eu-south-1":     "欧洲(米兰)",
	"eu-south-2":     "欧洲(西班牙)",
	"ca-central-1":   "加拿大(中部)",
	"ca-west-1":      "加拿大(卡尔加里)",
	"sa-east-1":      "南美(圣保罗)",
	"me-south-1":     "中东(巴林)",
	"me-central-1":   "中东(阿联酋)",
	"il-central-1":   "以色列(特拉维夫)",
	"af-south-1":     "非洲(开普敦)",
	"cn-north-1":     "中国(北京)",
	"cn-northwest-1": "中国(宁夏)",
}

var awsRegionPriority = map[string]int{
	"ap-east-1":      1,
	"ap-northeast-1": 2,
	"ap-southeast-1": 3,
	"ap-northeast-2": 4,
	"ap-northeast-3": 5,
	"us-west-2":      6,
	"us-west-1":      7,
	"us-east-1":      8,
	"eu-central-1":   9,
	"eu-west-2":      10,
}

// ListRegions queries all enabled AWS regions for this account via EC2 DescribeRegions.
func (p *AWSProvider) ListRegions(ctx context.Context, acc model.CloudAccount) ([]RegionInfo, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return nil, fmt.Errorf("请先填写 AWS Access Key ID / Secret Access Key")
	}
	queryRegion := firstRegionOrDefault(acc.Regions, "us-east-1")
	var resp struct {
		Regions []struct {
			RegionName  string `xml:"regionName"`
			OptInStatus string `xml:"optInStatus"`
		} `xml:"regionInfo>item"`
	}
	if err := p.callQuery(ctx, "ec2", queryRegion, "2016-11-15", "DescribeRegions", acc, map[string]string{
		"AllRegions": "false",
	}, &resp); err != nil {
		return nil, err
	}

	out := make([]RegionInfo, 0, len(resp.Regions))
	for _, r := range resp.Regions {
		if r.RegionName == "" {
			continue
		}
		if r.OptInStatus == "not-opted-in" {
			continue
		}
		name := awsRegionNames[r.RegionName]
		if name == "" {
			name = r.RegionName
		}
		out = append(out, RegionInfo{
			ID:         r.RegionName,
			Name:       name,
			MainlandCN: strings.HasPrefix(r.RegionName, "cn-"),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MainlandCN != out[j].MainlandCN {
			return out[i].MainlandCN
		}
		pi, oki := awsRegionPriority[out[i].ID]
		pj, okj := awsRegionPriority[out[j].ID]
		if oki && okj && pi != pj {
			return pi < pj
		}
		if oki != okj {
			return oki
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// CheckSpotEligibility runs a zero-cost AWS EC2 Spot preflight (DescribeSpotPriceHistory + RunInstances DryRun=true).
func (p *AWSProvider) CheckSpotEligibility(ctx context.Context, acc model.CloudAccount, region string) (*SpotCheckResult, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return &SpotCheckResult{
			Supported: false,
			Region:    region,
			Message:   "请先填写 AWS Access Key ID / Secret Access Key",
		}, nil
	}
	region = strings.TrimSpace(region)
	if region == "" {
		region = firstRegionOrDefault(acc.Regions, "ap-northeast-1")
	}

	res := &SpotCheckResult{
		Region:   region,
		Currency: "USD",
	}

	instType := normalizeAWSInstanceType(acc.InstanceType)
	res.InstanceType = instType

	// 1. Best-effort live Spot price via DescribeSpotPriceHistory (free API)
	var priceResp struct {
		Items []struct {
			SpotPrice string `xml:"spotPrice"`
		} `xml:"spotPriceHistorySet>item"`
	}
	if pErr := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeSpotPriceHistory", acc, map[string]string{
		"InstanceType.1":       instType,
		"ProductDescription.1": "Linux/UNIX",
		"MaxResults":           "1",
	}, &priceResp); pErr == nil && len(priceResp.Items) > 0 {
		if pr, err := strconv.ParseFloat(strings.TrimSpace(priceResp.Items[0].SpotPrice), 64); err == nil && pr > 0 {
			res.SpotPrice = &pr
		}
	}

	// 2. Resolve Ubuntu 22.04 AMI for accurate DryRun
	amiID := strings.TrimSpace(acc.ImageID)
	if amiID == "" || !strings.HasPrefix(amiID, "ami-") {
		resolvedAMI, err := p.resolveUbuntuAMI(ctx, acc, region)
		if err != nil {
			res.Supported = false
			res.Message = fmt.Sprintf("地域 %s 解析 Ubuntu AMI 失败", region)
			res.Reason = err.Error()
			return res, nil
		}
		amiID = resolvedAMI
	}

	// 3. Zero-cost RunInstances DryRun=true with Spot market options
	params := map[string]string{
		"DryRun":                                 "true",
		"ImageId":                                amiID,
		"InstanceType":                           instType,
		"MinCount":                               "1",
		"MaxCount":                               "1",
		"InstanceMarketOptions.MarketType":       "spot",
		"InstanceMarketOptions.SpotOptions.SpotInstanceType": "one-time",
	}
	dryErr := p.callQuery(ctx, "ec2", region, "2016-11-15", "RunInstances", acc, params, nil)
	if dryErr == nil || strings.Contains(dryErr.Error(), "DryRunOperation") {
		res.Supported = true
		res.Message = fmt.Sprintf("可开通 AWS Spot 抢占式实例（%s / %s 预检通过）", region, instType)
		return res, nil
	}

	errText := dryErr.Error()
	res.Supported = false
	switch {
	case strings.Contains(errText, "MaxSpotInstanceCountExceeded") || strings.Contains(errText, "VcpuLimitExceeded"):
		res.Message = "不可开通：AWS 账号 Spot vCPU 配额不足"
		res.Reason = "请在 AWS Service Quotas 控制台申请提升 All Standard Spot Instance Requests 配额，或关闭 Spot 使用按需实例。"
	case strings.Contains(errText, "OptInRequired") || strings.Contains(errText, "AuthFailure"):
		res.Message = fmt.Sprintf("不可开通：当前账号未启用地域 %s 或未完成账单验证", region)
		res.Reason = errText
	case strings.Contains(errText, "UnauthorizedOperation"):
		res.Message = "不可开通：IAM 权限不足（需 ec2:RunInstances 等权限）"
		res.Reason = errText
	case strings.Contains(errText, "InsufficientInstanceCapacity"):
		res.Message = fmt.Sprintf("地域 %s 的 %s 当前 Spot 库存不足，可更换地域或机型", region, instType)
		res.Reason = errText
	default:
		res.Message = "AWS Spot 抢占式实例预检未通过"
		res.Reason = errText
	}
	return res, nil
}

func (p *AWSProvider) CreateInstance(ctx context.Context, req ProvisionRequest) (*ProvisionResult, error) {
	if strings.TrimSpace(req.Account.AccessKeyID) == "" || strings.TrimSpace(req.Account.AccessKeySecret) == "" {
		return nil, fmt.Errorf("aws access key / secret key required")
	}
	userData, err := BuildUserData(req)
	if err != nil {
		return nil, err
	}

	region := strings.TrimSpace(req.Region)
	if region == "" {
		region = firstRegionOrDefault(req.Account.Regions, "ap-northeast-1")
	}

	// 1. Resolve Ubuntu 22.04 official Canonical AMI if blank or non-AWS format
	amiID := strings.TrimSpace(req.Account.ImageID)
	if amiID == "" || !strings.HasPrefix(amiID, "ami-") {
		resolvedAMI, amiErr := p.resolveUbuntuAMI(ctx, req.Account, region)
		if amiErr != nil {
			return nil, amiErr
		}
		amiID = resolvedAMI
	}

	// 2. Resolve VPC, Subnet & SecurityGroup (auto-create/reuse phantomrelay-auto-sg if blank)
	subnetID := strings.TrimSpace(req.Account.VSwitchID)
	vpcID := ""
	if subnetID != "" && strings.Contains(subnetID, "/") {
		parts := strings.SplitN(subnetID, "/", 2)
		vpcID = strings.TrimSpace(parts[0])
		subnetID = strings.TrimSpace(parts[1])
	}
	if subnetID != "" && vpcID == "" {
		vpcID = p.lookupSubnetVPC(ctx, req.Account, region, subnetID)
	}
	if vpcID == "" {
		vpcID = p.findDefaultVPC(ctx, req.Account, region)
	}
	if subnetID == "" && vpcID != "" {
		subnetID = p.findDefaultSubnet(ctx, req.Account, region, vpcID)
	}

	desiredCIDRs := p.enrichCIDRsForRegion(ctx, region, req.EffectiveCIDRs())
	sgID := strings.TrimSpace(req.Account.SecurityGroupID)
	if sgID == "" {
		autoSG, sgErr := p.ensureSecurityGroup(ctx, req.Account, region, vpcID, desiredCIDRs)
		if sgErr != nil {
			return nil, fmt.Errorf("aws ensureSecurityGroup (%s): %w", region, sgErr)
		}
		sgID = autoSG
	} else if len(desiredCIDRs) > 0 {
		_ = p.SyncSecurityGroupCIDRs(ctx, req.Account, region, desiredCIDRs)
	}

	// 3. Build RunInstances request
	instType := normalizeAWSInstanceType(req.Account.InstanceType)
	params := map[string]string{
		"ImageId":      amiID,
		"InstanceType": instType,
		"MinCount":     "1",
		"MaxCount":     "1",
		"UserData":     base64.StdEncoding.EncodeToString([]byte(userData)),
		"TagSpecification.1.ResourceType": "instance",
		"TagSpecification.1.Tag.1.Key":    "Name",
		"TagSpecification.1.Tag.1.Value":  req.NodeName,
		"TagSpecification.1.Tag.2.Key":    "managed-by",
		"TagSpecification.1.Tag.2.Value":  "phantomrelay",
		"TagSpecification.1.Tag.3.Key":    "pool",
		"TagSpecification.1.Tag.3.Value":  req.PoolName,
		"TagSpecification.1.Tag.4.Key":    "expire-at",
		"TagSpecification.1.Tag.4.Value":  strconv.FormatInt(req.AutoReleaseAt.Unix(), 10),
	}

	// Always attach a public IPv4 on eth0 (works even on subnets with MapPublicIpOnLaunch=false)
	params["NetworkInterface.1.DeviceIndex"] = "0"
	params["NetworkInterface.1.AssociatePublicIpAddress"] = "true"
	if subnetID != "" {
		params["NetworkInterface.1.SubnetId"] = subnetID
	}
	if sgID != "" {
		params["NetworkInterface.1.Groups.1"] = sgID
	}

	if req.Account.SpotEnabled {
		params["InstanceMarketOptions.MarketType"] = "spot"
		params["InstanceMarketOptions.SpotOptions.SpotInstanceType"] = "one-time"
	}

	var runResp struct {
		Instances []struct {
			InstanceID string `xml:"instanceId"`
			IPAddress  string `xml:"ipAddress"`
		} `xml:"instancesSet>item"`
	}
	if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "RunInstances", req.Account, params, &runResp); err != nil {
		// Fallback to t3a.micro if t3.micro is unsupported in this AZ/region
		if instType == "t3.micro" && (strings.Contains(err.Error(), "Unsupported") || strings.Contains(err.Error(), "InsufficientInstanceCapacity")) {
			params["InstanceType"] = "t3a.micro"
			err = p.callQuery(ctx, "ec2", region, "2016-11-15", "RunInstances", req.Account, params, &runResp)
		}
		if err != nil {
			return nil, fmt.Errorf("aws RunInstances (%s/%s): %w", region, params["InstanceType"], err)
		}
	}
	if len(runResp.Instances) == 0 || runResp.Instances[0].InstanceID == "" {
		return nil, fmt.Errorf("aws RunInstances returned empty instance set")
	}

	instanceID := runResp.Instances[0].InstanceID
	ip := runResp.Instances[0].IPAddress
	if ip == "" {
		ip, err = p.waitPublicIP(ctx, req.Account, region, instanceID)
		if err != nil {
			rbCtx, rbCancel := context.WithTimeout(context.Background(), 45*time.Second)
			_ = p.DestroyInstance(rbCtx, req.Account, region, instanceID, "")
			rbCancel()
			return nil, err
		}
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

func (p *AWSProvider) disassociateAndReleaseEIP(ctx context.Context, acc model.CloudAccount, region, eipID, assocID string) {
	if assocID != "" {
		_ = p.callQuery(ctx, "ec2", region, "2016-11-15", "DisassociateAddress", acc, map[string]string{
			"AssociationId": assocID,
		}, nil)
	}
	if eipID == "" {
		return
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		err := p.callQuery(ctx, "ec2", region, "2016-11-15", "ReleaseAddress", acc, map[string]string{
			"AllocationId": eipID,
		}, nil)
		if err == nil || strings.Contains(err.Error(), "InvalidAllocationID.NotFound") {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func (p *AWSProvider) DestroyInstance(ctx context.Context, acc model.CloudAccount, region, instanceID, eipID string) error {
	if region == "" {
		region = firstRegionOrDefault(acc.Regions, "ap-northeast-1")
	}
	// Discover any EIPs attached to this instance so we disassociate and release them cleanly
	var toRelease []struct{ allocID, assocID string }
	seen := make(map[string]struct{})
	if instanceID != "" {
		var addrResp struct {
			Items []struct {
				AllocationID  string `xml:"allocationId"`
				AssociationID string `xml:"associationId"`
			} `xml:"addressesSet>item"`
		}
		if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeAddresses", acc, map[string]string{
			"Filter.1.Name":    "instance-id",
			"Filter.1.Value.1": instanceID,
		}, &addrResp); err == nil {
			for _, it := range addrResp.Items {
				if it.AllocationID != "" {
					seen[it.AllocationID] = struct{}{}
					toRelease = append(toRelease, struct{ allocID, assocID string }{it.AllocationID, it.AssociationID})
				}
			}
		}
	}
	if eipID != "" {
		if _, ok := seen[eipID]; !ok {
			toRelease = append(toRelease, struct{ allocID, assocID string }{eipID, ""})
		}
	}
	for _, it := range toRelease {
		p.disassociateAndReleaseEIP(ctx, acc, region, it.allocID, it.assocID)
	}
	if instanceID == "" {
		return nil
	}
	return p.callQuery(ctx, "ec2", region, "2016-11-15", "TerminateInstances", acc, map[string]string{
		"InstanceId.1": instanceID,
	}, nil)
}

func (p *AWSProvider) SwapEIP(ctx context.Context, acc model.CloudAccount, node model.Node) (string, string, int, error) {
	region := node.Region
	if region == "" {
		region = firstRegionOrDefault(acc.Regions, "ap-northeast-1")
	}
	var allocResp struct {
		PublicIP     string `xml:"publicIp"`
		AllocationID string `xml:"allocationId"`
	}
	if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "AllocateAddress", acc, map[string]string{
		"Domain":                             "vpc",
		"TagSpecification.1.ResourceType":    "elastic-ip",
		"TagSpecification.1.Tag.1.Key":       "managed-by",
		"TagSpecification.1.Tag.1.Value":     "phantomrelay",
	}, &allocResp); err != nil {
		return "", "", 0, err
	}
	if allocResp.AllocationID == "" || allocResp.PublicIP == "" {
		return "", "", 0, fmt.Errorf("aws AllocateAddress returned empty allocation")
	}
	if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "AssociateAddress", acc, map[string]string{
		"AllocationId":       allocResp.AllocationID,
		"InstanceId":         node.InstanceID,
		"AllowReassociation": "true",
	}, nil); err != nil {
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 25*time.Second)
		p.disassociateAndReleaseEIP(rbCtx, acc, region, allocResp.AllocationID, "")
		rbCancel()
		return "", "", 0, err
	}
	// Release old EIP after new EIP is cleanly bound (with retry & fresh context so InUse never leaks it)
	if node.EIPAllocationID != "" && node.EIPAllocationID != allocResp.AllocationID {
		relCtx, relCancel := context.WithTimeout(context.Background(), 25*time.Second)
		p.disassociateAndReleaseEIP(relCtx, acc, region, node.EIPAllocationID, "")
		relCancel()
	}
	return allocResp.PublicIP, allocResp.AllocationID, node.ListenPort, nil
}

// ReapOrphanEIPs sweeps unassociated AWS Elastic IPs tagged managed-by=phantomrelay
// so no idle EIP billing leaks occur.
func (p *AWSProvider) ReapOrphanEIPs(ctx context.Context, acc model.CloudAccount) (int, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return 0, nil
	}
	reaped := 0
	for _, region := range acc.Regions {
		var resp struct {
			Items []struct {
				AllocationID  string `xml:"allocationId"`
				AssociationID string `xml:"associationId"`
				InstanceID    string `xml:"instanceId"`
			} `xml:"addressesSet>item"`
		}
		if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeAddresses", acc, map[string]string{
			"Filter.1.Name":    "tag:managed-by",
			"Filter.1.Value.1": "phantomrelay",
		}, &resp); err != nil {
			continue
		}
		for _, it := range resp.Items {
			if it.AllocationID == "" || it.AssociationID != "" || it.InstanceID != "" {
				continue
			}
			if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "ReleaseAddress", acc, map[string]string{
				"AllocationId": it.AllocationID,
			}, nil); err == nil {
				reaped++
			}
		}
	}
	return reaped, nil
}

func (p *AWSProvider) RenewLease(ctx context.Context, acc model.CloudAccount, region, instanceID string, newReleaseAt time.Time) error {
	if instanceID == "" {
		return nil
	}
	if region == "" {
		region = firstRegionOrDefault(acc.Regions, "ap-northeast-1")
	}
	return p.callQuery(ctx, "ec2", region, "2016-11-15", "CreateTags", acc, map[string]string{
		"ResourceId.1": instanceID,
		"Tag.1.Key":    "expire-at",
		"Tag.1.Value":  strconv.FormatInt(newReleaseAt.Unix(), 10),
	}, nil)
}

// SyncSecurityGroupCIDRs declaratively aligns PhantomRelay-managed ingress rules (IPv4 + IPv6)
// in the configured or auto-managed AWS SecurityGroup, pruning stale managed rules only.
func (p *AWSProvider) SyncSecurityGroupCIDRs(ctx context.Context, acc model.CloudAccount, region string, desiredCIDRs []string) error {
	if region == "" {
		region = firstRegionOrDefault(acc.Regions, "ap-northeast-1")
	}
	enriched := p.enrichCIDRsForRegion(ctx, region, desiredCIDRs)
	if len(enriched) == 0 {
		return nil
	}
	sgID := strings.TrimSpace(acc.SecurityGroupID)
	if sgID == "" {
		vpcID := p.findDefaultVPC(ctx, acc, region)
		_, err := p.ensureSecurityGroup(ctx, acc, region, vpcID, enriched)
		return err
	}
	return p.syncSecurityGroupRules(ctx, acc, region, sgID, enriched)
}

func (p *AWSProvider) SyncSecurityGroup(ctx context.Context, acc model.CloudAccount, region, oldIP, newIP string) error {
	newCIDR, _, ok := NormalizeIngressCIDR(newIP)
	if !ok {
		return nil
	}
	return p.SyncSecurityGroupCIDRs(ctx, acc, region, []string{newCIDR})
}

func (p *AWSProvider) ListManagedInstances(ctx context.Context, acc model.CloudAccount) ([]ManagedInstance, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return nil, nil
	}
	var list []ManagedInstance
	for _, region := range acc.Regions {
		var resp struct {
			Reservations []struct {
				Instances []struct {
					InstanceID string `xml:"instanceId"`
					State      struct {
						Name string `xml:"name"`
					} `xml:"instanceState"`
					IPAddress  string `xml:"ipAddress"`
					LaunchTime string `xml:"launchTime"`
					Tags       []struct {
						Key   string `xml:"key"`
						Value string `xml:"value"`
					} `xml:"tagSet>item"`
				} `xml:"instancesSet>item"`
			} `xml:"reservationSet>item"`
		}
		err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeInstances", acc, map[string]string{
			"Filter.1.Name":    "tag:managed-by",
			"Filter.1.Value.1": "phantomrelay",
		}, &resp)
		if err != nil {
			continue
		}
		for _, resv := range resp.Reservations {
			for _, inst := range resv.Instances {
				st := strings.ToLower(inst.State.Name)
				if st == "terminated" || st == "shutting-down" {
					continue
				}
				var createdAt time.Time
				if inst.LaunchTime != "" {
					if parsed, err := time.Parse(time.RFC3339, inst.LaunchTime); err == nil {
						createdAt = parsed
					}
				}
				var exp time.Time
				for _, tg := range inst.Tags {
					if tg.Key == "expire-at" {
						if unix, err := strconv.ParseInt(tg.Value, 10, 64); err == nil {
							exp = time.Unix(unix, 0)
						}
					}
				}
				statusUpper := strings.ToUpper(st)
				list = append(list, ManagedInstance{
					InstanceID: inst.InstanceID,
					PublicIP:   inst.IPAddress,
					Region:     region,
					Status:     statusUpper,
					CreatedAt:  createdAt,
					ExpireAt:   exp,
				})
			}
		}
	}
	return list, nil
}

// =========================================================================
// AWS Helper Methods (AMI, VPC/Subnet, Security Group, Public IP wait)
// =========================================================================

func normalizeAWSInstanceType(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" || strings.HasPrefix(t, "ecs.") || strings.HasPrefix(t, "S5.") || strings.HasPrefix(t, "SA2.") || strings.HasPrefix(t, "BF1.") || strings.HasPrefix(t, "sim") {
		return "t3.micro"
	}
	return t
}

func firstRegionOrDefault(regions []string, def string) string {
	for _, r := range regions {
		if s := strings.TrimSpace(r); s != "" {
			return s
		}
	}
	return def
}

func (p *AWSProvider) resolveUbuntuAMI(ctx context.Context, acc model.CloudAccount, region string) (string, error) {
	// Official Canonical AWS account ID (Global: 099720109477, China: 837727238323)
	owner := "099720109477"
	if strings.HasPrefix(region, "cn-") {
		owner = "837727238323"
	}
	var resp struct {
		Images []struct {
			ImageID      string `xml:"imageId"`
			CreationDate string `xml:"creationDate"`
		} `xml:"imagesSet>item"`
	}
	err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeImages", acc, map[string]string{
		"Owner.1":          owner,
		"Filter.1.Name":    "name",
		"Filter.1.Value.1": "ubuntu/images/hvm-ssd/ubuntu-jammy-22.04-amd64-server-*",
		"Filter.2.Name":    "architecture",
		"Filter.2.Value.1": "x86_64",
		"Filter.3.Name":    "state",
		"Filter.3.Value.1": "available",
	}, &resp)
	if err != nil {
		return "", fmt.Errorf("aws DescribeImages (%s): %w", region, err)
	}
	if len(resp.Images) == 0 {
		return "", fmt.Errorf("no available Ubuntu 22.04 AMI found in aws region %s", region)
	}
	sort.Slice(resp.Images, func(i, j int) bool {
		return resp.Images[i].CreationDate > resp.Images[j].CreationDate
	})
	return resp.Images[0].ImageID, nil
}

func (p *AWSProvider) findDefaultVPC(ctx context.Context, acc model.CloudAccount, region string) string {
	var resp struct {
		Vpcs []struct {
			VpcID     string `xml:"vpcId"`
			IsDefault bool   `xml:"isDefault"`
		} `xml:"vpcSet>item"`
	}
	if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeVpcs", acc, nil, &resp); err != nil {
		return ""
	}
	for _, v := range resp.Vpcs {
		if v.IsDefault {
			return v.VpcID
		}
	}
	if len(resp.Vpcs) > 0 {
		return resp.Vpcs[0].VpcID
	}
	return ""
}

func (p *AWSProvider) lookupSubnetVPC(ctx context.Context, acc model.CloudAccount, region, subnetID string) string {
	var resp struct {
		Subnets []struct {
			VpcID string `xml:"vpcId"`
		} `xml:"subnetSet>item"`
	}
	if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeSubnets", acc, map[string]string{
		"SubnetId.1": subnetID,
	}, &resp); err == nil && len(resp.Subnets) > 0 {
		return resp.Subnets[0].VpcID
	}
	return ""
}

func (p *AWSProvider) findDefaultSubnet(ctx context.Context, acc model.CloudAccount, region, vpcID string) string {
	var resp struct {
		Subnets []struct {
			SubnetID            string `xml:"subnetId"`
			DefaultForAz        bool   `xml:"defaultForAz"`
			MapPublicIPOnLaunch bool   `xml:"mapPublicIpOnLaunch"`
		} `xml:"subnetSet>item"`
	}
	if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeSubnets", acc, map[string]string{
		"Filter.1.Name":    "vpc-id",
		"Filter.1.Value.1": vpcID,
	}, &resp); err != nil || len(resp.Subnets) == 0 {
		return ""
	}
	for _, s := range resp.Subnets {
		if s.DefaultForAz || s.MapPublicIPOnLaunch {
			return s.SubnetID
		}
	}
	return resp.Subnets[0].SubnetID
}

func (p *AWSProvider) enrichCIDRsForRegion(ctx context.Context, region string, baseCIDRs []string) []string {
	extras := make([]string, 0, len(baseCIDRs)+1)
	extras = append(extras, baseCIDRs...)
	if !strings.HasPrefix(region, "cn-") && p.endpointGen == nil {
		if intlIP := p.detectOverseasEgressIP(ctx); intlIP != "" {
			extras = append(extras, intlIP)
		}
	}
	return BuildDesiredCIDRs("", "", "", false, extras)
}

func (p *AWSProvider) ensureSecurityGroup(ctx context.Context, acc model.CloudAccount, region, vpcID string, desiredCIDRs []string) (string, error) {
	params := map[string]string{
		"Filter.1.Name":    "group-name",
		"Filter.1.Value.1": ManagedSGName,
	}
	if vpcID != "" {
		params["Filter.2.Name"] = "vpc-id"
		params["Filter.2.Value.1"] = vpcID
	}
	var descResp struct {
		Groups []struct {
			GroupID string `xml:"groupId"`
		} `xml:"securityGroupInfo>item"`
	}
	sgID := ""
	if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeSecurityGroups", acc, params, &descResp); err == nil && len(descResp.Groups) > 0 {
		sgID = descResp.Groups[0].GroupID
	}

	if sgID == "" {
		createParams := map[string]string{
			"GroupName":        ManagedSGName,
			"GroupDescription": "Auto-managed by PhantomRelay (locks ingress to local gateway CIDRs)",
		}
		if vpcID != "" {
			createParams["VpcId"] = vpcID
		}
		var createResp struct {
			GroupID string `xml:"groupId"`
		}
		if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "CreateSecurityGroup", acc, createParams, &createResp); err != nil {
			return "", err
		}
		sgID = createResp.GroupID
	}
	if sgID == "" {
		return "", fmt.Errorf("failed to resolve aws security group")
	}

	cidrs := desiredCIDRs
	if len(cidrs) == 0 {
		cidrs = []string{"0.0.0.0/0"}
	}
	if err := p.syncSecurityGroupRules(ctx, acc, region, sgID, cidrs); err != nil {
		return "", err
	}
	return sgID, nil
}

func (p *AWSProvider) syncSecurityGroupRules(ctx context.Context, acc model.CloudAccount, region, sgID string, desiredCIDRs []string) error {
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

	existingManagedV4 := make(map[string]struct{})
	existingManagedV6 := make(map[string]struct{})
	existingAnyV4 := make(map[string]struct{})
	existingAnyV6 := make(map[string]struct{})
	var descResp struct {
		Groups []struct {
			GroupID       string `xml:"groupId"`
			IPPermissions []struct {
				IPProtocol string `xml:"ipProtocol"`
				IPRanges   []struct {
					CidrIP      string `xml:"cidrIp"`
					Description string `xml:"description"`
				} `xml:"ipRanges>item"`
				IPv6Ranges []struct {
					CidrIPv6    string `xml:"cidrIpv6"`
					Description string `xml:"description"`
				} `xml:"ipv6Ranges>item"`
			} `xml:"ipPermissions>item"`
		} `xml:"securityGroupInfo>item"`
	}
	describedOK := false
	if err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeSecurityGroups", acc, map[string]string{
		"GroupId.1": sgID,
	}, &descResp); err == nil && len(descResp.Groups) > 0 {
		describedOK = true
		for _, perm := range descResp.Groups[0].IPPermissions {
			if perm.IPProtocol != "-1" {
				continue
			}
			for _, r := range perm.IPRanges {
				if c, isV6, ok := NormalizeIngressCIDR(r.CidrIP); ok && !isV6 {
					existingAnyV4[c] = struct{}{}
					if r.Description == ManagedSGDescription {
						existingManagedV4[c] = struct{}{}
					}
				}
			}
			for _, r := range perm.IPv6Ranges {
				if c, isV6, ok := NormalizeIngressCIDR(r.CidrIPv6); ok && isV6 {
					existingAnyV6[c] = struct{}{}
					if r.Description == ManagedSGDescription {
						existingManagedV6[c] = struct{}{}
					}
				}
			}
		}
	}

	// 1. Authorize missing rules first (zero-downtime during IP switch)
	for _, c := range v4List {
		if _, exists := existingAnyV4[c]; !exists {
			if err := p.authorizeIngressCIDR(ctx, acc, region, sgID, c, false); err != nil {
				return err
			}
		}
	}
	for _, c := range v6List {
		if _, exists := existingAnyV6[c]; !exists {
			if err := p.authorizeIngressCIDR(ctx, acc, region, sgID, c, true); err != nil {
				return err
			}
		}
	}

	// 2. Revoke stale PhantomRelay-managed rules only (never touch user-owned rules)
	if describedOK {
		for c := range existingManagedV4 {
			if _, want := desiredV4[c]; !want {
				_ = p.revokeIngressCIDR(ctx, acc, region, sgID, c, false)
			}
		}
		for c := range existingManagedV6 {
			if _, want := desiredV6[c]; !want {
				_ = p.revokeIngressCIDR(ctx, acc, region, sgID, c, true)
			}
		}
	}
	return nil
}

func (p *AWSProvider) authorizeIngressCIDR(ctx context.Context, acc model.CloudAccount, region, sgID, cidr string, isV6 bool) error {
	params := map[string]string{
		"GroupId":                    sgID,
		"IpPermissions.1.IpProtocol": "-1",
	}
	if isV6 {
		params["IpPermissions.1.Ipv6Ranges.1.CidrIpv6"] = cidr
		params["IpPermissions.1.Ipv6Ranges.1.Description"] = ManagedSGDescription
	} else {
		params["IpPermissions.1.IpRanges.1.CidrIp"] = cidr
		params["IpPermissions.1.IpRanges.1.Description"] = ManagedSGDescription
	}
	err := p.callQuery(ctx, "ec2", region, "2016-11-15", "AuthorizeSecurityGroupIngress", acc, params, nil)
	if err != nil && strings.Contains(err.Error(), "InvalidPermission.Duplicate") {
		return nil
	}
	return err
}

func (p *AWSProvider) revokeIngressCIDR(ctx context.Context, acc model.CloudAccount, region, sgID, cidr string, isV6 bool) error {
	params := map[string]string{
		"GroupId":                    sgID,
		"IpPermissions.1.IpProtocol": "-1",
	}
	if isV6 {
		params["IpPermissions.1.Ipv6Ranges.1.CidrIpv6"] = cidr
	} else {
		params["IpPermissions.1.IpRanges.1.CidrIp"] = cidr
	}
	return p.callQuery(ctx, "ec2", region, "2016-11-15", "RevokeSecurityGroupIngress", acc, params, nil)
}

func (p *AWSProvider) detectOverseasEgressIP(ctx context.Context) string {
	client := p.ipv4ProbeClient
	if client == nil {
		client = NewFamilyHTTPClient("tcp4", 2500*time.Millisecond)
	}
	endpoints := []string{
		"https://api-ipv4.ip.sb/ip",
		"https://api4.ipify.org",
		"https://ipv4.icanhazip.com",
	}
	for _, ep := range endpoints {
		dCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		req, err := http.NewRequestWithContext(dCtx, http.MethodGet, ep, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "curl/8.0")
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
		_ = resp.Body.Close()
		cancel()
		candidate := strings.TrimSpace(string(raw))
		if ip := net.ParseIP(candidate); IsPublicIP(ip) && ip.To4() != nil {
			return ip.To4().String()
		}
	}
	return ""
}

func (p *AWSProvider) waitPublicIP(ctx context.Context, acc model.CloudAccount, region, instanceID string) (string, error) {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var resp struct {
			Reservations []struct {
				Instances []struct {
					IPAddress string `xml:"ipAddress"`
				} `xml:"instancesSet>item"`
			} `xml:"reservationSet>item"`
		}
		err := p.callQuery(ctx, "ec2", region, "2016-11-15", "DescribeInstances", acc, map[string]string{
			"InstanceId.1": instanceID,
		}, &resp)
		if err == nil && len(resp.Reservations) > 0 && len(resp.Reservations[0].Instances) > 0 {
			if ip := resp.Reservations[0].Instances[0].IPAddress; ip != "" {
				return ip, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return "", fmt.Errorf("timeout waiting for aws instance %s public IP", instanceID)
}

// =========================================================================
// AWS Signature Version 4 (AWS4-HMAC-SHA256) Query API Client
// =========================================================================

func (p *AWSProvider) callQuery(ctx context.Context, service, region, version, action string, acc model.CloudAccount, extra map[string]string, out any) error {
	form := url.Values{}
	form.Set("Action", action)
	form.Set("Version", version)
	for k, v := range extra {
		form.Set(k, v)
	}
	bodyStr := form.Encode()
	bodyBytes := []byte(bodyStr)

	endpoint, host, signRegion := p.endpointFor(service, region)
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	authHeader := signAWSv4(
		http.MethodPost,
		"/",
		"",
		host,
		"application/x-www-form-urlencoded; charset=utf-8",
		amzDate,
		dateStamp,
		signRegion,
		service,
		acc.AccessKeyID,
		acc.AccessKeySecret,
		bodyBytes,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("Authorization", authHeader)

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode >= 300 {
		if code, msg := parseAWSErrorXML(raw); code != "" {
			return fmt.Errorf("%s: %s", code, msg)
		}
		return fmt.Errorf("aws %s %s error (%d): %s", service, action, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		if err := xml.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode aws %s response: %w", action, err)
		}
	}
	return nil
}

func signAWSv4(method, canonicalURI, canonicalQuery, host, contentType, amzDate, dateStamp, region, service, accessKey, secretKey string, payload []byte) string {
	payloadHash := sha256Hex(payload)
	canonicalHeaders := fmt.Sprintf("content-type:%s\nhost:%s\nx-amz-date:%s\n", contentType, host, amzDate)
	signedHeaders := "content-type;host;x-amz-date"
	canonicalRequest := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s",
		method, canonicalURI, canonicalQuery, canonicalHeaders, signedHeaders, payloadHash)

	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	stringToSign := fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%s",
		amzDate, credentialScope, sha256Hex([]byte(canonicalRequest)))

	kDate := hmacSHA256([]byte("AWS4"+secretKey), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	return fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, credentialScope, signedHeaders, signature)
}

func parseAWSErrorXML(raw []byte) (string, string) {
	// EC2 format: <Response><Errors><Error><Code>...</Code><Message>...</Message></Error></Errors></Response>
	var ec2Err struct {
		Errors []struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		} `xml:"Errors>Error"`
	}
	if xml.Unmarshal(raw, &ec2Err) == nil && len(ec2Err.Errors) > 0 && ec2Err.Errors[0].Code != "" {
		return ec2Err.Errors[0].Code, ec2Err.Errors[0].Message
	}
	// STS/Query format: <ErrorResponse><Error><Code>...</Code><Message>...</Message></Error></ErrorResponse>
	var stsErr struct {
		Code    string `xml:"Error>Code"`
		Message string `xml:"Error>Message"`
	}
	if xml.Unmarshal(raw, &stsErr) == nil && stsErr.Code != "" {
		return stsErr.Code, stsErr.Message
	}
	return "", ""
}
