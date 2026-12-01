package cloud

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"phantomrelay/internal/model"
)

func TestTencentProviderLifecycleAndTC3(t *testing.T) {
	spotMode := "ok" // "ok", "quota", "balance"
	diskFallbackTriggered := false

	p := NewTencentProvider()
	p.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			auth := req.Header.Get("Authorization")
			if !strings.HasPrefix(auth, "TC3-HMAC-SHA256 Credential=AKIDTEST123/") {
				t.Errorf("unexpected TC3 Authorization header: %s", auth)
			}
			action := req.Header.Get("X-TC-Action")
			rawBody, _ := io.ReadAll(req.Body)
			var body map[string]any
			_ = json.Unmarshal(rawBody, &body)

			switch action {
			case "DescribeRegions":
				return jsonResponse(200, `{"Response":{"TotalCount":3,"RegionSet":[
					{"Region":"ap-singapore","RegionName":"新加坡","RegionState":"AVAILABLE"},
					{"Region":"ap-shanghai","RegionName":"华东地区(上海)","RegionState":"AVAILABLE"},
					{"Region":"ap-offline","RegionName":"已下线","RegionState":"UNAVAILABLE"}
				]}}`), nil
			case "DescribeAccountBalance":
				// Units are fen (cents): 25050 -> 250.50 CNY
				return jsonResponse(200, `{"Response":{"Balance":25050,"RealBalance":25050,"CashAccountBalance":20000,"FreezeAmount":500}}`), nil
			case "DescribeAccountQuota":
				return jsonResponse(200, `{"Response":{"AccountQuotaOverview":{"AccountQuota":{"SpotPaidQuotaSet":[{"TotalQuota":20,"UsedQuota":2,"RemainingQuota":18,"Zone":"ap-shanghai-2"}]}}}}`), nil
			case "DescribeZoneInstanceConfigInfos":
				if filters, ok := body["Filters"].([]any); ok {
					for _, f := range filters {
						if fm, ok := f.(map[string]any); ok && fm["Name"] == "instance-type" {
							return jsonResponse(200, `{"Response":{"InstanceTypeQuotaSet":[
								{"Zone":"ap-shanghai-2","InstanceType":"S5.SMALL1","Status":"SELL","Cpu":1,"Memory":1,"Price":{"UnitPriceDiscount":0.04,"UnitPrice":0.10}}
							]}}`), nil
						}
					}
				}
				return jsonResponse(200, `{"Response":{"InstanceTypeQuotaSet":[
					{"Zone":"ap-shanghai-2","InstanceType":"S5.MEDIUM4","Status":"SELL","Cpu":2,"Memory":4,"Price":{"UnitPriceDiscount":0.12,"UnitPrice":0.25}},
					{"Zone":"ap-shanghai-2","InstanceType":"S5.SMALL1","Status":"SELL","Cpu":1,"Memory":1,"Price":{"UnitPriceDiscount":0.04,"UnitPrice":0.10}}
				]}}`), nil
			case "DescribeImages":
				return jsonResponse(200, `{"Response":{"ImageSet":[
					{"ImageId":"img-arm","ImageName":"Ubuntu 22.04 ARM64","OsName":"Ubuntu Server 22.04 LTS 64bit ARM"},
					{"ImageId":"img-u22","ImageName":"Ubuntu Server 22.04 LTS 64位","OsName":"Ubuntu Server 22.04 LTS 64bit"}
				]}}`), nil
			case "DescribeSubnets":
				return jsonResponse(200, `{"Response":{"SubnetSet":[{"VpcId":"vpc-tx1","SubnetId":"subnet-tx1","Zone":"ap-shanghai-2","IsDefault":true}]}}`), nil
			case "DescribeSecurityGroups":
				return jsonResponse(200, `{"Response":{"SecurityGroupSet":[]}}`), nil
			case "CreateSecurityGroup":
				return jsonResponse(200, `{"Response":{"SecurityGroup":{"SecurityGroupId":"sg-tx-auto"}}}`), nil
			case "DescribeSecurityGroupPolicies":
				return jsonResponse(200, `{"Response":{"SecurityGroupPolicySet":{"Egress":[],"Ingress":[]}}}`), nil
			case "CreateSecurityGroupPolicies":
				// Verify Ingress and Egress are never sent together (Tencent Cloud restriction)
				if pol, ok := body["SecurityGroupPolicySet"].(map[string]any); ok {
					if _, hasIn := pol["Ingress"]; hasIn {
						if _, hasOut := pol["Egress"]; hasOut {
							t.Errorf("CreateSecurityGroupPolicies must not send Ingress and Egress together")
						}
					}
				}
				return jsonResponse(200, `{"Response":{"RequestId":"req-sg"}}`), nil
			case "RunInstances":
				if dry, ok := body["DryRun"].(bool); ok && dry {
					switch spotMode {
					case "quota":
						return jsonResponse(200, `{"Response":{"Error":{"Code":"LimitExceeded.SpotQuota","Message":"spot quota is 0"}}}`), nil
					case "balance":
						return jsonResponse(200, `{"Response":{"Error":{"Code":"InsufficientBalance","Message":"balance below 100"}}}`), nil
					default:
						return jsonResponse(200, `{"Response":{"Error":{"Code":"DryRunOperation","Message":"Request would have succeeded"}}}`), nil
					}
				}
				// Verify CLOUD_BSSD -> CLOUD_PREMIUM automatic fallback
				if sd, ok := body["SystemDisk"].(map[string]any); ok && sd["DiskType"] == "CLOUD_BSSD" {
					diskFallbackTriggered = true
					return jsonResponse(200, `{"Response":{"Error":{"Code":"InvalidSystemDisk.NotSupported","Message":"CLOUD_BSSD unsupported"}}}`), nil
				}
				return jsonResponse(200, `{"Response":{"InstanceIdSet":["ins-tx-001"]}}`), nil
			case "DescribeInstances":
				return jsonResponse(200, `{"Response":{"InstanceSet":[
					{"InstanceId":"ins-tx-001","InstanceState":"RUNNING","CreatedTime":"2026-11-27T10:00:00Z","PublicIpAddresses":["124.221.10.20"],"Tags":[{"Key":"managed-by","Value":"phantomrelay"},{"Key":"expire-at","Value":"1900000000"}]},
					{"InstanceId":"ins-tx-dead","InstanceState":"TERMINATING","PublicIpAddresses":["124.221.10.99"]}
				]}}`), nil
			case "DescribeAddresses":
				return jsonResponse(200, `{"Response":{"AddressSet":[{"AddressId":"eip-tx-001","AddressStatus":"UNBIND"}]}}`), nil
			case "AllocateAddresses":
				return jsonResponse(200, `{"Response":{"AddressSet":["eip-tx-002"]}}`), nil
			case "DisassociateAddress", "ReleaseAddresses", "AssociateAddress", "TerminateInstances":
				return jsonResponse(200, `{"Response":{"RequestId":"req-ok"}}`), nil
			default:
				t.Errorf("unexpected tencent action: %s", action)
				return jsonResponse(400, `{"Response":{"Error":{"Code":"UnknownAction","Message":"bad"}}}`), nil
			}
		}),
	}

	ctx := context.Background()
	acc := model.CloudAccount{
		ID:              "acc-tx",
		Name:            "Tencent SH",
		Provider:        model.ProviderTencent,
		AccessKeyID:     "AKIDTEST123",
		AccessKeySecret: "TXSECRET456",
		Regions:         []string{"ap-shanghai"},
		SpotEnabled:     true,
	}

	// CheckAccount
	chk, err := p.CheckAccount(ctx, acc)
	if err != nil || !chk.OK || chk.AvailableAmount == nil || *chk.AvailableAmount != 250.50 || *chk.FreezeAmount != 5.0 {
		t.Fatalf("CheckAccount failed: err=%v chk=%+v", err, chk)
	}

	// ListRegions skips UNAVAILABLE and sorts mainland first
	regs, err := p.ListRegions(ctx, acc)
	if err != nil || len(regs) != 2 || regs[0].ID != "ap-shanghai" || !regs[0].MainlandCN || regs[1].ID != "ap-singapore" {
		t.Fatalf("ListRegions unexpected: err=%v regs=%+v", err, regs)
	}

	// CheckSpotEligibility OK picks cheapest S5.SMALL1 + parses quota & price
	spotOK, err := p.CheckSpotEligibility(ctx, acc, "ap-shanghai")
	if err != nil || !spotOK.Supported || spotOK.InstanceType != "S5.SMALL1" || spotOK.RemainingQuota == nil || *spotOK.RemainingQuota != 18 || spotOK.SpotPrice == nil || *spotOK.SpotPrice != 0.04 {
		t.Fatalf("CheckSpotEligibility ok failed: err=%v res=%+v", err, spotOK)
	}

	// CheckSpotEligibility quota error
	spotMode = "quota"
	spotQuota, err := p.CheckSpotEligibility(ctx, acc, "ap-shanghai")
	if err != nil || spotQuota.Supported || !strings.Contains(spotQuota.Message, "配额") {
		t.Fatalf("expected quota rejection, got err=%v res=%+v", err, spotQuota)
	}

	// CheckSpotEligibility balance error
	spotMode = "balance"
	spotBal, err := p.CheckSpotEligibility(ctx, acc, "ap-shanghai")
	if err != nil || spotBal.Supported || !strings.Contains(spotBal.Message, "余额") {
		t.Fatalf("expected balance rejection, got err=%v res=%+v", err, spotBal)
	}
	spotMode = "ok"

	// CreateInstance triggers auto SG, Ubuntu 22.04 x86_64 image, and CLOUD_BSSD -> CLOUD_PREMIUM fallback
	res, err := p.CreateInstance(ctx, ProvisionRequest{
		Account:       acc,
		NodeName:      "rp-tx-01",
		Region:        "ap-shanghai",
		Protocol:      model.ProtocolSS2022,
		ListenPort:    34567,
		Credential:    "AAAAAAAAAAAAAAAAAAAAAA==",
		LocalPublicIP: "223.104.208.107",
		AutoReleaseAt: time.Now().Add(2 * time.Hour),
		PoolName:      "test-pool",
	})
	if err != nil || res.InstanceID != "ins-tx-001" || res.PublicIP != "124.221.10.20" {
		t.Fatalf("CreateInstance failed: err=%v res=%+v", err, res)
	}
	if !diskFallbackTriggered {
		t.Fatalf("expected CLOUD_BSSD -> CLOUD_PREMIUM fallback to trigger")
	}

	// SwapEIP
	newIP, newEIP, port, err := p.SwapEIP(ctx, acc, model.Node{
		InstanceID:      "ins-tx-001",
		EIPAllocationID: "eip-tx-001",
		Region:          "ap-shanghai",
		ListenPort:      34567,
	})
	if err != nil || newIP != "124.221.10.20" || newEIP != "eip-tx-002" || port != 34567 {
		t.Fatalf("SwapEIP failed: err=%v ip=%s eip=%s port=%d", err, newIP, newEIP, port)
	}

	// ListManagedInstances filters out TERMINATING
	managed, err := p.ListManagedInstances(ctx, acc)
	if err != nil || len(managed) != 1 || managed[0].InstanceID != "ins-tx-001" || managed[0].CreatedAt.IsZero() || managed[0].ExpireAt.Unix() != 1900000000 {
		t.Fatalf("ListManagedInstances unexpected: err=%v list=%+v", err, managed)
	}

	// DestroyInstance
	if err := p.DestroyInstance(ctx, acc, "ap-shanghai", "ins-tx-001", newEIP); err != nil {
		t.Fatalf("DestroyInstance failed: %v", err)
	}
}
