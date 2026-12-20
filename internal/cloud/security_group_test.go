package cloud

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"phantomrelay/internal/model"
)

func TestNormalizeAndBuildDesiredCIDRs(t *testing.T) {
	// Reject loopback, private, link-local, CGNAT, and invalid strings
	for _, bad := range []string{"", "127.0.0.1", "127.0.0.1/32", "10.0.0.1", "192.168.1.5", "100.64.1.2", "::1", "::1/128", "fe80::1", "not-an-ip"} {
		if c, _, ok := NormalizeIngressCIDR(bad); ok {
			t.Fatalf("expected %q to be rejected, got %q", bad, c)
		}
	}

	// IPv4 bare -> /32
	c4, isV6, ok := NormalizeIngressCIDR("223.104.208.107")
	if !ok || isV6 || c4 != "223.104.208.107/32" {
		t.Fatalf("unexpected IPv4 norm: %q v6=%v ok=%v", c4, isV6, ok)
	}

	// IPv6 bare -> /64 prefix aggregation (two privacy temp addresses in same /64 collapse to one CIDR)
	c6a, isV6a, okA := NormalizeIngressCIDR("2409:8a1e:1234:5678:aaaa:bbbb:cccc:1111")
	c6b, isV6b, okB := NormalizeIngressCIDR("2409:8a1e:1234:5678:9999:8888:7777:2222")
	if !okA || !isV6a || !okB || !isV6b || c6a != "2409:8a1e:1234:5678::/64" || c6a != c6b {
		t.Fatalf("expected /64 aggregation match, got %q and %q", c6a, c6b)
	}

	// BuildDesiredCIDRs with syncIPv6=false ignores directIPv6 but keeps explicit extra IPv6 CIDR
	noV6 := BuildDesiredCIDRs("223.104.208.107", "45.32.10.20", "2409:8a1e:1234:5678::1", false, []string{"127.0.0.1", "8.8.8.0/24"})
	v4, v6 := SplitCIDRsByFamily(noV6)
	if len(v4) != 3 || len(v6) != 0 {
		t.Fatalf("unexpected split (syncIPv6=false): v4=%v v6=%v", v4, v6)
	}

	withV6 := BuildDesiredCIDRs("223.104.208.107", "45.32.10.20", "2409:8a1e:1234:5678::abcd", true, nil)
	v4, v6 = SplitCIDRsByFamily(withV6)
	if len(v4) != 2 || len(v6) != 1 || v6[0] != "2409:8a1e:1234:5678::/64" {
		t.Fatalf("unexpected split (syncIPv6=true): v4=%v v6=%v", v4, v6)
	}
}

func TestAliyunDeclarativeSGIPv4IPv6AndAutoSG(t *testing.T) {
	var authorizedV4, authorizedV6, revokedV4, revokedV6 []string
	createdSG := false

	p := NewAliyunProvider()
	p.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rawBody, _ := io.ReadAll(req.Body)
			vals := verifyAliyunRPCSignature(t, string(rawBody), "secret")
			switch vals.Get("Action") {
			case "DescribeVpcs":
				return jsonResponse(200, `{"Vpcs":{"Vpc":[{"VpcId":"vpc-ali-1","IsDefault":true}]}}`), nil
			case "DescribeSecurityGroups":
				return jsonResponse(200, `{"SecurityGroups":{"SecurityGroup":[]}}`), nil
			case "CreateSecurityGroup":
				createdSG = true
				return jsonResponse(200, `{"SecurityGroupId":"sg-ali-auto"}`), nil
			case "DescribeSecurityGroupAttribute":
				return jsonResponse(200, `{"Permissions":{"Permission":[
					{"Direction":"ingress","IpProtocol":"all","SourceCidrIp":"1.1.1.1/32","Description":"phantomrelay-local-gateway"},
					{"Direction":"ingress","IpProtocol":"all","SourceCidrIp":"9.9.9.9/32","Description":"user-ssh-rule"},
					{"Direction":"ingress","IpProtocol":"all","Ipv6SourceCidrIp":"2409:8a00:1::/64","Description":"phantomrelay-local-gateway"}
				]}}`), nil
			case "AuthorizeSecurityGroup":
				if c := vals.Get("SourceCidrIp"); c != "" {
					authorizedV4 = append(authorizedV4, c)
				}
				if c := vals.Get("Ipv6SourceCidrIp"); c != "" {
					authorizedV6 = append(authorizedV6, c)
				}
				return jsonResponse(200, `{"RequestId":"ok"}`), nil
			case "RevokeSecurityGroup":
				if c := vals.Get("SourceCidrIp"); c != "" {
					revokedV4 = append(revokedV4, c)
				}
				if c := vals.Get("Ipv6SourceCidrIp"); c != "" {
					revokedV6 = append(revokedV6, c)
				}
				return jsonResponse(200, `{"RequestId":"ok"}`), nil
			default:
				t.Errorf("unexpected action: %s", vals.Get("Action"))
				return jsonResponse(400, `{}`), nil
			}
		}),
	}

	acc := model.CloudAccount{
		Provider:        model.ProviderAliyun,
		AccessKeyID:     "LTAI5tTest",
		AccessKeySecret: "secret",
		Regions:         []string{"cn-shanghai"},
	}
	err := p.SyncSecurityGroupCIDRs(context.Background(), acc, "cn-shanghai", []string{
		"2.2.2.2/32",
		"2409:8a1e:1234:5678::/64",
	})
	if err != nil {
		t.Fatalf("SyncSecurityGroupCIDRs failed: %v", err)
	}
	if !createdSG {
		t.Fatalf("expected Aliyun auto SecurityGroup creation when SecurityGroupID is blank")
	}
	if len(authorizedV4) != 1 || authorizedV4[0] != "2.2.2.2/32" {
		t.Fatalf("unexpected authorizedV4: %v", authorizedV4)
	}
	if len(authorizedV6) != 1 || authorizedV6[0] != "2409:8a1e:1234:5678::/64" {
		t.Fatalf("unexpected authorizedV6: %v", authorizedV6)
	}
	// Must revoke stale managed 1.1.1.1/32 and 2409:8a00:1::/64, never touch user-ssh-rule 9.9.9.9/32
	if len(revokedV4) != 1 || revokedV4[0] != "1.1.1.1/32" {
		t.Fatalf("unexpected revokedV4: %v", revokedV4)
	}
	if len(revokedV6) != 1 || revokedV6[0] != "2409:8a00:1::/64" {
		t.Fatalf("unexpected revokedV6: %v", revokedV6)
	}
}

func TestTencentDeclarativeSGPruneIPv6AndRenewLease(t *testing.T) {
	var createdIngress []map[string]any
	var deletedIngress []map[string]any
	tagUpdated := false

	p := NewTencentProvider()
	p.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			action := req.Header.Get("X-TC-Action")
			rawBody, _ := io.ReadAll(req.Body)
			var body map[string]any
			_ = json.Unmarshal(rawBody, &body)

			switch action {
			case "DescribeSecurityGroupPolicies":
				return jsonResponse(200, `{"Response":{"SecurityGroupPolicySet":{
					"Egress":[{"Protocol":"ALL","Port":"ALL","CidrBlock":"0.0.0.0/0","Action":"ACCEPT"}],
					"Ingress":[
						{"Protocol":"ALL","Port":"ALL","CidrBlock":"1.1.1.1/32","Action":"ACCEPT","PolicyDescription":"phantomrelay-local-gateway"},
						{"Protocol":"ALL","Port":"ALL","CidrBlock":"9.9.9.9/32","Action":"ACCEPT","PolicyDescription":"manual-ops"},
						{"Protocol":"ALL","Port":"ALL","Ipv6CidrBlock":"2409:8a00:1::/64","Action":"ACCEPT","PolicyDescription":"phantomrelay-local-gateway"}
					]
				}}}`), nil
			case "CreateSecurityGroupPolicies":
				pol := body["SecurityGroupPolicySet"].(map[string]any)
				if in, ok := pol["Ingress"].([]any); ok {
					for _, item := range in {
						createdIngress = append(createdIngress, item.(map[string]any))
					}
				}
				return jsonResponse(200, `{"Response":{"RequestId":"ok"}}`), nil
			case "DeleteSecurityGroupPolicies":
				pol := body["SecurityGroupPolicySet"].(map[string]any)
				if in, ok := pol["Ingress"].([]any); ok {
					for _, item := range in {
						deletedIngress = append(deletedIngress, item.(map[string]any))
					}
				}
				return jsonResponse(200, `{"Response":{"RequestId":"ok"}}`), nil
			case "ModifyResourceTags":
				if res, _ := body["Resource"].(string); strings.Contains(res, "qcs::cvm:ap-shanghai:uin/:instance/ins-123") {
					tagUpdated = true
				}
				return jsonResponse(200, `{"Response":{"RequestId":"ok"}}`), nil
			default:
				t.Errorf("unexpected tencent action: %s", action)
				return jsonResponse(400, `{}`), nil
			}
		}),
	}

	acc := model.CloudAccount{
		Provider:        model.ProviderTencent,
		AccessKeyID:     "AKIDTEST",
		AccessKeySecret: "TXSECRET",
		Regions:         []string{"ap-shanghai"},
		SecurityGroupID: "sg-tx-custom",
	}
	err := p.SyncSecurityGroupCIDRs(context.Background(), acc, "ap-shanghai", []string{
		"2.2.2.2/32",
		"2409:8a1e:1234:5678::/64",
	})
	if err != nil {
		t.Fatalf("SyncSecurityGroupCIDRs failed: %v", err)
	}
	if len(createdIngress) != 2 {
		t.Fatalf("expected 2 created ingress rules (v4+v6), got %+v", createdIngress)
	}
	if len(deletedIngress) != 2 {
		t.Fatalf("expected 2 pruned stale managed rules (never user rule), got %+v", deletedIngress)
	}
	for _, d := range deletedIngress {
		if d["CidrBlock"] == "9.9.9.9/32" {
			t.Fatalf("deleted user-owned rule 9.9.9.9/32!")
		}
	}

	if err := p.RenewLease(context.Background(), acc, "ap-shanghai", "ins-123", time.Now().Add(3*time.Hour)); err != nil {
		t.Fatalf("RenewLease failed: %v", err)
	}
	if !tagUpdated {
		t.Fatalf("expected Tencent RenewLease to call ModifyResourceTags for expire-at")
	}
}

func TestAWSDeclarativeSGPruneAndIPv6(t *testing.T) {
	var authV4, authV6, revV4, revV6 []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "text/xml")
		switch r.FormValue("Action") {
		case "DescribeSecurityGroups":
			_, _ = w.Write([]byte(`<DescribeSecurityGroupsResponse><securityGroupInfo><item><groupId>sg-aws-1</groupId><ipPermissions><item><ipProtocol>-1</ipProtocol><ipRanges><item><cidrIp>1.1.1.1/32</cidrIp><description>phantomrelay-local-gateway</description></item><item><cidrIp>9.9.9.9/32</cidrIp><description>office-vpn</description></item></ipRanges><ipv6Ranges><item><cidrIpv6>2409:8a00:1::/64</cidrIpv6><description>phantomrelay-local-gateway</description></item></ipv6Ranges></item></ipPermissions></item></securityGroupInfo></DescribeSecurityGroupsResponse>`))
		case "AuthorizeSecurityGroupIngress":
			if c := r.FormValue("IpPermissions.1.IpRanges.1.CidrIp"); c != "" {
				authV4 = append(authV4, c)
			}
			if c := r.FormValue("IpPermissions.1.Ipv6Ranges.1.CidrIpv6"); c != "" {
				authV6 = append(authV6, c)
			}
			_, _ = w.Write([]byte(`<Response><return>true</return></Response>`))
		case "RevokeSecurityGroupIngress":
			if c := r.FormValue("IpPermissions.1.IpRanges.1.CidrIp"); c != "" {
				revV4 = append(revV4, c)
			}
			if c := r.FormValue("IpPermissions.1.Ipv6Ranges.1.CidrIpv6"); c != "" {
				revV6 = append(revV6, c)
			}
			_, _ = w.Write([]byte(`<Response><return>true</return></Response>`))
		default:
			t.Errorf("unexpected aws action: %s", r.FormValue("Action"))
		}
	}))
	defer srv.Close()

	p := NewAWSProvider()
	p.endpointGen = func(service, region string) string { return srv.URL + "/" }
	acc := model.CloudAccount{
		Provider:        model.ProviderAWS,
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		AccessKeySecret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		Regions:         []string{"ap-northeast-1"},
		SecurityGroupID: "sg-aws-1",
	}
	err := p.SyncSecurityGroupCIDRs(context.Background(), acc, "ap-northeast-1", []string{
		"2.2.2.2/32",
		"2409:8a1e:1234:5678::/64",
	})
	if err != nil {
		t.Fatalf("AWS SyncSecurityGroupCIDRs failed: %v", err)
	}
	if len(authV4) != 1 || authV4[0] != "2.2.2.2/32" || len(authV6) != 1 || authV6[0] != "2409:8a1e:1234:5678::/64" {
		t.Fatalf("unexpected aws auth: v4=%v v6=%v", authV4, authV6)
	}
	if len(revV4) != 1 || revV4[0] != "1.1.1.1/32" || len(revV6) != 1 || revV6[0] != "2409:8a00:1::/64" {
		t.Fatalf("unexpected aws revoke: v4=%v v6=%v", revV4, revV6)
	}
}
