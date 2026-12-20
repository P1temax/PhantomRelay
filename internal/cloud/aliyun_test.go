package cloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"phantomrelay/internal/model"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(body)),
	}
}

func verifyAliyunRPCSignature(t *testing.T, bodyStr, secret string) url.Values {
	t.Helper()
	vals, err := url.ParseQuery(bodyStr)
	if err != nil {
		t.Fatalf("parse aliyun form body: %v", err)
	}
	gotSig := vals.Get("Signature")
	if gotSig == "" {
		t.Fatalf("missing Signature parameter")
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		if k == "Signature" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, aliyunPercentEncode(k)+"="+aliyunPercentEncode(vals.Get(k)))
	}
	canonical := strings.Join(parts, "&")
	stringToSign := "POST&%2F&" + aliyunPercentEncode(canonical)
	mac := hmac.New(sha1.New, []byte(secret+"&"))
	mac.Write([]byte(stringToSign))
	wantSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if gotSig != wantSig {
		t.Fatalf("aliyun RPC signature mismatch: got %q want %q", gotSig, wantSig)
	}
	return vals
}

func TestAliyunProviderLifecycleAndRPCv1Signature(t *testing.T) {
	const testSecret = "aliyun-test-secret-xyz"
	lowBalanceMode := false
	noStockMode := false
	bssForbidden := false
	var actions []string

	p := NewAliyunProvider()
	p.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rawBody, _ := io.ReadAll(req.Body)
			vals := verifyAliyunRPCSignature(t, string(rawBody), testSecret)
			action := vals.Get("Action")
			actions = append(actions, action)

			switch action {
			case "DescribeRegions":
				return jsonResponse(200, `{"Regions":{"Region":[
					{"RegionId":"ap-southeast-1","LocalName":"新加坡"},
					{"RegionId":"cn-hongkong","LocalName":"中国香港"},
					{"RegionId":"cn-shanghai","LocalName":"华东2（上海）"},
					{"RegionId":"cn-beijing","LocalName":"华北2（北京）"}
				]}}`), nil
			case "QueryAccountBalance":
				if bssForbidden {
					return jsonResponse(403, `{"Code":"NoPermission","Message":"RAM user has no BSS permission"}`), nil
				}
				if lowBalanceMode {
					return jsonResponse(200, `{"Data":{"AvailableAmount":"45.50","AvailableCashAmount":"45.50","Currency":"CNY"}}`), nil
				}
				return jsonResponse(200, `{"Data":{"AvailableAmount":"1,234.56","AvailableCashAmount":"1,200.00","Currency":"CNY"}}`), nil
			case "DescribeAvailableResource":
				if noStockMode {
					return jsonResponse(200, `{"AvailableZones":{"AvailableZone":[{"Status":"SoldOut"}]}}`), nil
				}
				return jsonResponse(200, `{"AvailableZones":{"AvailableZone":[{"Status":"Available","AvailableResources":{"AvailableResource":[{"SupportedResources":{"SupportedResource":[{"Value":"ecs.e-c1m1.large","Status":"Available"}]}}]}}]}}`), nil
			case "DescribeSecurityGroupAttribute":
				return jsonResponse(200, `{"Permissions":{"Permission":[]}}`), nil
			case "AuthorizeSecurityGroup", "RevokeSecurityGroup", "ModifyInstanceAutoReleaseTime",
				"UnassociateEipAddress", "ReleaseEipAddress", "AssociateEipAddress", "DeleteInstance":
				return jsonResponse(200, `{"RequestId":"req-ok"}`), nil
			case "RunInstances":
				if vals.Get("SpotStrategy") != "SpotAsPriceGo" {
					t.Errorf("expected SpotAsPriceGo, got %q", vals.Get("SpotStrategy"))
				}
				if vals.Get("Tag.1.Key") != "managed-by" || vals.Get("Tag.1.Value") != "phantomrelay" {
					t.Errorf("missing managed-by tag")
				}
				return jsonResponse(200, `{"InstanceIdSets":{"InstanceIdSet":["i-ali-001"]}}`), nil
			case "DescribeInstances":
				return jsonResponse(200, `{"Instances":{"Instance":[{
					"InstanceId":"i-ali-001",
					"Status":"Running",
					"AutoReleaseTime":"2026-12-01T12:00:00Z",
					"PublicIpAddress":{"IpAddress":["47.96.1.2"]},
					"EipAddress":{"AllocationId":"eip-ali-001","IpAddress":"47.96.9.9"}
				}]}}`), nil
			case "DescribeEipAddresses":
				id := vals.Get("AllocationId")
				if id == "" {
					id = "eip-ali-001"
				}
				return jsonResponse(200, `{"EipAddresses":{"EipAddress":[{"AllocationId":"`+id+`","Status":"Available"}]}}`), nil
			case "AllocateEipAddress":
				return jsonResponse(200, `{"AllocationId":"eip-ali-002","EipAddress":"47.96.8.8"}`), nil
			default:
				t.Errorf("unexpected aliyun action: %s", action)
				return jsonResponse(400, `{"Code":"UnknownAction"}`), nil
			}
		}),
	}

	ctx := context.Background()
	acc := model.CloudAccount{
		ID:              "acc-ali",
		Name:            "Aliyun SH",
		Provider:        model.ProviderAliyun,
		AccessKeyID:     "LTAI5tTestKeyID",
		AccessKeySecret: testSecret,
		Regions:         []string{"cn-shanghai"},
		SpotEnabled:     true,
		SecurityGroupID: "sg-ali-123",
	}

	// Empty AK/SK check
	badChk, err := p.CheckAccount(ctx, model.CloudAccount{Provider: model.ProviderAliyun})
	if err != nil || badChk.OK {
		t.Fatalf("expected empty AK/SK to fail CheckAccount, got err=%v chk=%+v", err, badChk)
	}

	// CheckAccount happy path with comma-formatted balance
	chk, err := p.CheckAccount(ctx, acc)
	if err != nil || !chk.OK || chk.RegionsCount != 4 || chk.AvailableAmount == nil || *chk.AvailableAmount != 1234.56 {
		t.Fatalf("CheckAccount failed: err=%v chk=%+v", err, chk)
	}

	// CheckAccount with BSS permission warning still succeeds
	bssForbidden = true
	chkWarn, err := p.CheckAccount(ctx, acc)
	if err != nil || !chkWarn.OK || chkWarn.BalanceWarning == "" {
		t.Fatalf("expected BalanceWarning on BSS 403, got err=%v chk=%+v", err, chkWarn)
	}
	bssForbidden = false

	// ListRegions mainland CN sorted before HK & Singapore
	regs, err := p.ListRegions(ctx, acc)
	if err != nil || len(regs) != 4 {
		t.Fatalf("ListRegions failed: err=%v len=%d", err, len(regs))
	}
	if !regs[0].MainlandCN || !regs[1].MainlandCN || regs[2].MainlandCN || regs[3].MainlandCN {
		t.Fatalf("expected mainland regions first, got %+v", regs)
	}
	if regs[0].ID != "cn-beijing" || regs[1].ID != "cn-shanghai" {
		t.Fatalf("unexpected mainland region order: %+v", regs)
	}

	// CheckSpotEligibility OK
	spotOK, err := p.CheckSpotEligibility(ctx, acc, "cn-shanghai")
	if err != nil || !spotOK.Supported || spotOK.InstanceType != "ecs.e-c1m1.large" {
		t.Fatalf("CheckSpotEligibility ok failed: err=%v res=%+v", err, spotOK)
	}

	// CheckSpotEligibility rejected when balance < 100 CNY
	lowBalanceMode = true
	spotLow, err := p.CheckSpotEligibility(ctx, acc, "cn-shanghai")
	if err != nil || spotLow.Supported || !strings.Contains(spotLow.Message, "100") {
		t.Fatalf("expected low balance rejection, got err=%v res=%+v", err, spotLow)
	}
	lowBalanceMode = false

	// CheckSpotEligibility rejected when no stock
	noStockMode = true
	spotEmpty, err := p.CheckSpotEligibility(ctx, acc, "cn-shanghai")
	if err != nil || spotEmpty.Supported {
		t.Fatalf("expected sold out rejection, got err=%v res=%+v", err, spotEmpty)
	}
	noStockMode = false

	// CreateInstance
	res, err := p.CreateInstance(ctx, ProvisionRequest{
		Account:       acc,
		NodeName:      "rp-ali-01",
		Region:        "cn-shanghai",
		Protocol:      model.ProtocolSS2022,
		ListenPort:    23456,
		Credential:    "AAAAAAAAAAAAAAAAAAAAAA==",
		LocalPublicIP: "1.2.3.4",
		AutoReleaseAt: time.Now().Add(2 * time.Hour),
		PoolName:      "test-pool",
	})
	if err != nil || res.InstanceID != "i-ali-001" || res.PublicIP != "47.96.9.9" {
		t.Fatalf("CreateInstance failed: err=%v res=%+v", err, res)
	}

	// SwapEIP
	newIP, newEIP, port, err := p.SwapEIP(ctx, acc, model.Node{
		InstanceID:      "i-ali-001",
		EIPAllocationID: "eip-ali-001",
		Region:          "cn-shanghai",
		ListenPort:      23456,
	})
	if err != nil || newIP != "47.96.8.8" || newEIP != "eip-ali-002" || port != 23456 {
		t.Fatalf("SwapEIP failed: err=%v ip=%s eip=%s port=%d", err, newIP, newEIP, port)
	}

	// RenewLease & SyncSecurityGroup
	if err := p.RenewLease(ctx, acc, "cn-shanghai", "i-ali-001", time.Now().Add(3*time.Hour)); err != nil {
		t.Fatalf("RenewLease failed: %v", err)
	}
	if err := p.SyncSecurityGroup(ctx, acc, "cn-shanghai", "1.2.3.4", "5.6.7.8"); err != nil {
		t.Fatalf("SyncSecurityGroup failed: %v", err)
	}

	// ListManagedInstances & DestroyInstance
	managed, err := p.ListManagedInstances(ctx, acc)
	if err != nil || len(managed) != 1 || managed[0].InstanceID != "i-ali-001" || managed[0].EIPID != "eip-ali-001" {
		t.Fatalf("ListManagedInstances failed: err=%v list=%+v", err, managed)
	}
	if err := p.DestroyInstance(ctx, acc, "cn-shanghai", "i-ali-001", newEIP); err != nil {
		t.Fatalf("DestroyInstance failed: %v", err)
	}
	if len(actions) == 0 {
		t.Fatalf("expected recorded actions")
	}
}
