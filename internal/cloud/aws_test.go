package cloud

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"phantomrelay/internal/model"
)

func TestAWSProviderLifecycleAndSigV4(t *testing.T) {
	spotFailMode := false
	var lastAuth string
	var seenActions []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/") {
			t.Errorf("unexpected AWS SigV4 header: %s", auth)
		}
		lastAuth = auth
		action := r.FormValue("Action")
		seenActions = append(seenActions, action)

		w.Header().Set("Content-Type", "text/xml")
		switch action {
		case "GetCallerIdentity":
			_, _ = w.Write([]byte(`<GetCallerIdentityResponse><GetCallerIdentityResult><Account>123456789012</Account><Arn>arn:aws:iam::123456789012:user/phantomrelay</Arn></GetCallerIdentityResult></GetCallerIdentityResponse>`))
		case "DescribeRegions":
			_, _ = w.Write([]byte(`<DescribeRegionsResponse><regionInfo><item><regionName>us-east-1</regionName><optInStatus>opt-in-not-required</optInStatus></item><item><regionName>ap-northeast-1</regionName><optInStatus>opt-in-not-required</optInStatus></item><item><regionName>ap-east-1</regionName><optInStatus>opted-in</optInStatus></item></regionInfo></DescribeRegionsResponse>`))
		case "DescribeSpotPriceHistory":
			_, _ = w.Write([]byte(`<DescribeSpotPriceHistoryResponse><spotPriceHistorySet><item><spotPrice>0.003800</spotPrice></item></spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`))
		case "DescribeImages":
			_, _ = w.Write([]byte(`<DescribeImagesResponse><imagesSet><item><imageId>ami-old111</imageId><creationDate>2025-01-01T00:00:00.000Z</creationDate></item><item><imageId>ami-new999</imageId><creationDate>2026-10-01T00:00:00.000Z</creationDate></item></imagesSet></DescribeImagesResponse>`))
		case "DescribeVpcs":
			_, _ = w.Write([]byte(`<DescribeVpcsResponse><vpcSet><item><vpcId>vpc-def123</vpcId><isDefault>true</isDefault></item></vpcSet></DescribeVpcsResponse>`))
		case "DescribeSubnets":
			_, _ = w.Write([]byte(`<DescribeSubnetsResponse><subnetSet><item><subnetId>subnet-pub123</subnetId><vpcId>vpc-def123</vpcId><defaultForAz>true</defaultForAz></item></subnetSet></DescribeSubnetsResponse>`))
		case "DescribeSecurityGroups":
			_, _ = w.Write([]byte(`<DescribeSecurityGroupsResponse><securityGroupInfo></securityGroupInfo></DescribeSecurityGroupsResponse>`))
		case "CreateSecurityGroup":
			_, _ = w.Write([]byte(`<CreateSecurityGroupResponse><groupId>sg-auto999</groupId></CreateSecurityGroupResponse>`))
		case "AuthorizeSecurityGroupIngress", "RevokeSecurityGroupIngress", "CreateTags", "TerminateInstances", "DisassociateAddress", "ReleaseAddress", "AssociateAddress":
			_, _ = w.Write([]byte(`<Response><return>true</return></Response>`))
		case "DescribeAddresses":
			_, _ = w.Write([]byte(`<DescribeAddressesResponse><addressesSet><item><allocationId>eipalloc-998877</allocationId><associationId>eipassoc-112233</associationId></item></addressesSet></DescribeAddressesResponse>`))
		case "RunInstances":
			if r.FormValue("DryRun") == "true" {
				w.WriteHeader(http.StatusPreconditionFailed)
				if spotFailMode {
					_, _ = w.Write([]byte(`<Response><Errors><Error><Code>MaxSpotInstanceCountExceeded</Code><Message>Max spot instance count exceeded</Message></Error></Errors></Response>`))
				} else {
					_, _ = w.Write([]byte(`<Response><Errors><Error><Code>DryRunOperation</Code><Message>Request would have succeeded, but DryRun flag is set.</Message></Error></Errors></Response>`))
				}
				return
			}
			if r.FormValue("ImageId") != "ami-new999" {
				t.Errorf("expected newest AMI ami-new999, got %s", r.FormValue("ImageId"))
			}
			if r.FormValue("NetworkInterface.1.Groups.1") != "sg-auto999" {
				t.Errorf("expected auto SG sg-auto999, got %s", r.FormValue("NetworkInterface.1.Groups.1"))
			}
			_, _ = w.Write([]byte(`<RunInstancesResponse><instancesSet><item><instanceId>i-0abc123456</instanceId><ipAddress>54.238.12.34</ipAddress></item></instancesSet></RunInstancesResponse>`))
		case "AllocateAddress":
			_, _ = w.Write([]byte(`<AllocateAddressResponse><publicIp>13.114.56.78</publicIp><allocationId>eipalloc-998877</allocationId></AllocateAddressResponse>`))
		case "DescribeInstances":
			_, _ = w.Write([]byte(`<DescribeInstancesResponse><reservationSet><item><instancesSet><item><instanceId>i-0abc123456</instanceId><instanceState><name>running</name></instanceState><ipAddress>54.238.12.34</ipAddress><launchTime>2026-11-27T10:00:00Z</launchTime><tagSet><item><key>managed-by</key><value>phantomrelay</value></item><item><key>expire-at</key><value>1900000000</value></item></tagSet></item></instancesSet></item></reservationSet></DescribeInstancesResponse>`))
		default:
			t.Errorf("unexpected action: %s", action)
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	p := NewAWSProvider()
	p.endpointGen = func(service, region string) string { return srv.URL + "/" }

	acc := model.CloudAccount{
		ID:              "acc-aws-test",
		Name:            "AWS Tokyo",
		Provider:        model.ProviderAWS,
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		AccessKeySecret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		Regions:         []string{"ap-northeast-1"},
		SpotEnabled:     true,
	}
	ctx := context.Background()

	// 1. CheckAccount
	chk, err := p.CheckAccount(ctx, acc)
	if err != nil || !chk.OK || chk.RegionsCount != 3 || !strings.Contains(chk.Message, "123456789012") {
		t.Fatalf("CheckAccount failed: err=%v chk=%+v", err, chk)
	}
	if lastAuth == "" {
		t.Fatalf("expected SigV4 header")
	}

	// 2. ListRegions (ap-east-1 sorted before ap-northeast-1 before us-east-1)
	regs, err := p.ListRegions(ctx, acc)
	if err != nil || len(regs) != 3 || regs[0].ID != "ap-east-1" || regs[1].ID != "ap-northeast-1" {
		t.Fatalf("ListRegions unexpected: err=%v regs=%+v", err, regs)
	}

	// 3. CheckSpotEligibility (supported via DryRunOperation)
	spotOK, err := p.CheckSpotEligibility(ctx, acc, "ap-northeast-1")
	if err != nil || !spotOK.Supported || spotOK.SpotPrice == nil || *spotOK.SpotPrice != 0.0038 || spotOK.Currency != "USD" {
		t.Fatalf("CheckSpotEligibility ok failed: err=%v res=%+v", err, spotOK)
	}

	// 4. CheckSpotEligibility (quota exceeded)
	spotFailMode = true
	spotBad, err := p.CheckSpotEligibility(ctx, acc, "ap-northeast-1")
	if err != nil || spotBad.Supported || !strings.Contains(spotBad.Message, "配额") {
		t.Fatalf("CheckSpotEligibility fail mode unexpected: err=%v res=%+v", err, spotBad)
	}
	spotFailMode = false

	// 5. CreateInstance
	res, err := p.CreateInstance(ctx, ProvisionRequest{
		Account:       acc,
		NodeName:      "rp-aws-0001",
		Region:        "ap-northeast-1",
		Protocol:      model.ProtocolSS2022,
		ListenPort:    34567,
		Credential:    "AAAAAAAAAAAAAAAAAAAAAA==",
		LocalPublicIP: "223.104.208.107",
		AutoReleaseAt: time.Now().Add(2 * time.Hour),
		PoolName:      "test-pool",
	})
	if err != nil || res.InstanceID != "i-0abc123456" || res.PublicIP != "54.238.12.34" {
		t.Fatalf("CreateInstance failed: err=%v res=%+v", err, res)
	}

	// 6. SwapEIP
	newIP, newEIP, port, err := p.SwapEIP(ctx, acc, model.Node{
		InstanceID: res.InstanceID,
		Region:     "ap-northeast-1",
		ListenPort: 34567,
	})
	if err != nil || newIP != "13.114.56.78" || newEIP != "eipalloc-998877" || port != 34567 {
		t.Fatalf("SwapEIP failed: err=%v ip=%s eip=%s port=%d", err, newIP, newEIP, port)
	}

	// 7. ListManagedInstances & DestroyInstance
	managed, err := p.ListManagedInstances(ctx, acc)
	if err != nil || len(managed) != 1 || managed[0].InstanceID != "i-0abc123456" || managed[0].CreatedAt.IsZero() {
		t.Fatalf("ListManagedInstances failed: err=%v list=%+v", err, managed)
	}
	if err := p.DestroyInstance(ctx, acc, "ap-northeast-1", res.InstanceID, newEIP); err != nil {
		t.Fatalf("DestroyInstance failed: %v", err)
	}
}
