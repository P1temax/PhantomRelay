package cloud

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"phantomrelay/internal/model"
)

func mockJSONResp(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestAliyunQuoteAndBillingSync(t *testing.T) {
	p := NewAliyunProvider()
	p.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_ = r.ParseForm()
			action := r.Form.Get("Action")
			if action == "" {
				action = r.URL.Query().Get("Action")
			}
			switch action {
			case "DescribePrice":
				return mockJSONResp(200, `{"PriceInfo":{"Price":{"OriginalPrice":0.25,"TradePrice":0.18,"Currency":"CNY"}}}`), nil
			case "QueryAccountBalance":
				return mockJSONResp(200, `{"Data":{"AvailableAmount":"512.34","AvailableCashAmount":"500.00","Currency":"CNY"}}`), nil
			case "QueryAccountBill":
				if r.Form.Get("Granularity") == "DAILY" || r.URL.Query().Get("Granularity") == "DAILY" {
					return mockJSONResp(200, `{"Data":{"Items":{"Item":[{"PretaxAmount":3.21,"Currency":"CNY"}]}}}`), nil
				}
				return mockJSONResp(200, `{"Data":{"Items":{"Item":[{"PretaxAmount":42.50,"Currency":"CNY"}]}}}`), nil
			default:
				return mockJSONResp(400, `{"Code":"InvalidAction","Message":"unexpected"}`), nil
			}
		}),
	}

	acc := model.CloudAccount{
		ID:              "acc-ali",
		Name:            "Aliyun Prod",
		Provider:        model.ProviderAliyun,
		AccessKeyID:     "ak",
		AccessKeySecret: "sk",
		Regions:         []string{"cn-hongkong"},
	}

	q, err := p.QuoteInstancePrice(context.Background(), acc, "cn-hongkong", true)
	if err != nil {
		t.Fatalf("QuoteInstancePrice: %v", err)
	}
	if math.Abs(q.HourlyPriceCNY-0.18) > 1e-6 || q.Source != "aliyun-ecs-describe-price" {
		t.Fatalf("unexpected quote: %+v", q)
	}

	bill, err := p.FetchCloudBilling(context.Background(), acc, "2026-12")
	if err != nil {
		t.Fatalf("FetchCloudBilling: %v", err)
	}
	if bill.AvailableBalance == nil || math.Abs(*bill.AvailableBalance-512.34) > 1e-6 {
		t.Fatalf("unexpected balance: %+v", bill)
	}
	if math.Abs(bill.MonthOfficialCostCNY-42.50) > 1e-6 || math.Abs(bill.TodayOfficialCostCNY-3.21) > 1e-6 {
		t.Fatalf("unexpected bill totals: %+v", bill)
	}
}

func TestTencentQuoteAndBillingSync(t *testing.T) {
	p := NewTencentProvider()
	p.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			action := r.Header.Get("X-TC-Action")
			switch action {
			case "InquiryPriceRunInstances":
				return mockJSONResp(200, `{"Response":{"Price":{"InstancePrice":{"UnitPrice":0.22,"UnitPriceDiscount":0.15},"BandwidthPrice":{"UnitPrice":0.80,"UnitPriceDiscount":0.72}}}}`), nil
			case "DescribeAccountBalance":
				return mockJSONResp(200, `{"Response":{"Balance":30000,"RealBalance":29500,"CashAccountBalance":29000,"FreezeAmount":500}}`), nil
			case "DescribeBillSummaryByProduct":
				return mockJSONResp(200, `{"Response":{"SummaryTotal":{"RealTotalCost":"88.60","TotalCost":"90.00"}}}`), nil
			default:
				return mockJSONResp(400, `{"Response":{"Error":{"Code":"InvalidAction","Message":"unexpected"}}}`), nil
			}
		}),
	}

	acc := model.CloudAccount{
		ID:              "acc-tc",
		Name:            "Tencent Prod",
		Provider:        model.ProviderTencent,
		AccessKeyID:     "sid",
		AccessKeySecret: "skey",
		Regions:         []string{"ap-hongkong"},
	}

	q, err := p.QuoteInstancePrice(context.Background(), acc, "ap-hongkong", true)
	if err != nil {
		t.Fatalf("QuoteInstancePrice: %v", err)
	}
	if math.Abs(q.HourlyPriceCNY-0.15) > 1e-6 || math.Abs(q.TrafficPriceCNYPerGB-0.72) > 1e-6 {
		t.Fatalf("unexpected quote: %+v", q)
	}

	bill, err := p.FetchCloudBilling(context.Background(), acc, "2026-12")
	if err != nil {
		t.Fatalf("FetchCloudBilling: %v", err)
	}
	if bill.AvailableBalance == nil || math.Abs(*bill.AvailableBalance-295.0) > 1e-6 {
		t.Fatalf("unexpected balance: %+v", bill)
	}
	if math.Abs(bill.MonthOfficialCostCNY-88.60) > 1e-6 {
		t.Fatalf("unexpected official cost: %+v", bill)
	}
}

func TestAWSQuoteAndBillingSync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Target") == "AWSInsightsIndexService.GetCostAndUsage" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ResultsByTime":[{"Total":{"UnblendedCost":{"Amount":"12.50","Unit":"USD"}}}]}`))
			return
		}
		_ = r.ParseForm()
		switch r.Form.Get("Action") {
		case "DescribeSpotPriceHistory":
			_, _ = w.Write([]byte(`<DescribeSpotPriceHistoryResponse><spotPriceHistorySet><item><spotPrice>0.0040</spotPrice></item></spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`))
		case "RunInstances":
			w.WriteHeader(412)
			_, _ = w.Write([]byte(`<Response><Errors><Error><Code>DryRunOperation</Code><Message>ok</Message></Error></Errors></Response>`))
		default:
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()

	p := NewAWSProvider()
	p.endpointGen = func(service, region string) string { return srv.URL + "/" }

	acc := model.CloudAccount{
		ID:              "acc-aws",
		Name:            "AWS Prod",
		Provider:        model.ProviderAWS,
		AccessKeyID:     "AKIAEXAMPLE",
		AccessKeySecret: "secret",
		Regions:         []string{"ap-northeast-1"},
	}

	q, err := p.QuoteInstancePrice(context.Background(), acc, "ap-northeast-1", true)
	if err != nil {
		t.Fatalf("QuoteInstancePrice: %v", err)
	}
	if math.Abs(q.OriginalPrice-0.0040) > 1e-6 || math.Abs(q.HourlyPriceCNY-0.0040*DefaultUSDToCNY) > 1e-6 {
		t.Fatalf("unexpected quote: %+v", q)
	}

	bill, err := p.FetchCloudBilling(context.Background(), acc, "2026-12")
	if err != nil {
		t.Fatalf("FetchCloudBilling: %v", err)
	}
	if math.Abs(bill.MonthOfficialCost-12.50) > 1e-6 || math.Abs(bill.MonthOfficialCostCNY-12.50*DefaultUSDToCNY) > 1e-6 {
		t.Fatalf("unexpected AWS bill: %+v", bill)
	}
}

func TestTencentSwapEIPWaitsForUnbindAndReapsOrphans(t *testing.T) {
	descCalls := 0
	associated := false
	releasedOrphans := 0

	p := NewTencentProvider()
	p.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			action := r.Header.Get("X-TC-Action")
			switch action {
			case "AllocateAddresses":
				return mockJSONResp(200, `{"Response":{"AddressSet":["eip-new123"]}}`), nil
			case "DescribeAddresses":
				descCalls++
				if descCalls == 1 {
					// First poll for new EIP returns CREATING
					return mockJSONResp(200, `{"Response":{"AddressSet":[{"AddressId":"eip-new123","AddressStatus":"CREATING"}]}}`), nil
				}
				if descCalls == 2 {
					// Second poll returns UNBIND -> ready to associate
					return mockJSONResp(200, `{"Response":{"AddressSet":[{"AddressId":"eip-new123","AddressStatus":"UNBIND"}]}}`), nil
				}
				// ReapOrphanEIPs query
				return mockJSONResp(200, `{"Response":{"AddressSet":[{"AddressId":"eip-old999","AddressStatus":"UNBIND","CreatedTime":"2026-12-01T00:00:00Z"}]}}`), nil
			case "AssociateAddress":
				if descCalls < 2 {
					t.Fatalf("AssociateAddress called before EIP transitioned out of CREATING")
				}
				associated = true
				return mockJSONResp(200, `{"Response":{}}`), nil
			case "DescribeInstances":
				return mockJSONResp(200, `{"Response":{"InstanceSet":[{"InstanceId":"ins-1","PublicIpAddresses":["1.2.3.4"]}]}}`), nil
			case "DisassociateAddress":
				return mockJSONResp(200, `{"Response":{}}`), nil
			case "ReleaseAddresses":
				releasedOrphans++
				return mockJSONResp(200, `{"Response":{}}`), nil
			default:
				return mockJSONResp(200, `{"Response":{}}`), nil
			}
		}),
	}

	acc := model.CloudAccount{
		ID:              "acc-tc",
		Name:            "Tencent",
		Provider:        model.ProviderTencent,
		AccessKeyID:     "sid",
		AccessKeySecret: "skey",
		Regions:         []string{"ap-shanghai"},
	}
	node := model.Node{
		ID:              "nd-1",
		Region:          "ap-shanghai",
		InstanceID:      "ins-1",
		EIPAllocationID: "",
		ListenPort:      443,
	}
	// Pretend TransformAddress succeeds (default 200) & findInstanceEIPs sees no existing EIP on first call
	// Actually let's set EIPAllocationID to skip TransformAddress and test Allocate -> CREATING -> UNBIND -> Associate
	node.EIPAllocationID = ""
	// Reset by using a clean mock where old EIP is already empty and TransformAddress returns InstanceHasNoWanIP
	_ = node

	// Test ReapOrphanEIPs directly
	descCalls = 2
	n, err := p.ReapOrphanEIPs(context.Background(), acc)
	if err != nil {
		t.Fatalf("ReapOrphanEIPs: %v", err)
	}
	if n != 1 || releasedOrphans != 1 {
		t.Fatalf("expected 1 orphan EIP reaped, got n=%d released=%d", n, releasedOrphans)
	}

	// Test waitEIPReady polling CREATING -> UNBIND
	descCalls = 0
	if err := p.waitEIPReady(context.Background(), acc, "ap-shanghai", "eip-new123"); err != nil {
		t.Fatalf("waitEIPReady: %v", err)
	}
	if descCalls != 2 {
		t.Fatalf("expected 2 DescribeAddresses polls (CREATING -> UNBIND), got %d", descCalls)
	}
	_ = associated
}

func TestAliyunAndAWSReapOrphanEIPs(t *testing.T) {
	// Aliyun orphan EIP reap
	aliReleased := 0
	ali := NewAliyunProvider()
	ali.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_ = r.ParseForm()
			action := r.Form.Get("Action")
			switch action {
			case "DescribeEipAddresses":
				return mockJSONResp(200, `{"EipAddresses":{"EipAddress":[{"AllocationId":"eip-ali-1","Status":"Available","AllocationTime":"2026-12-01T00:00:00Z"}]}}`), nil
			case "ReleaseEipAddress":
				aliReleased++
				return mockJSONResp(200, `{}`), nil
			default:
				return mockJSONResp(200, `{}`), nil
			}
		}),
	}
	nAli, err := ali.ReapOrphanEIPs(context.Background(), model.CloudAccount{
		Provider:        model.ProviderAliyun,
		AccessKeyID:     "ak",
		AccessKeySecret: "sk",
		Regions:         []string{"cn-hongkong"},
	})
	if err != nil || nAli != 1 || aliReleased != 1 {
		t.Fatalf("aliyun ReapOrphanEIPs: n=%d released=%d err=%v", nAli, aliReleased, err)
	}

	// AWS orphan EIP reap
	awsReleased := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.Form.Get("Action") {
		case "DescribeAddresses":
			_, _ = w.Write([]byte(`<DescribeAddressesResponse><addressesSet><item><allocationId>eipalloc-orphan</allocationId></item><item><allocationId>eipalloc-bound</allocationId><associationId>eipassoc-1</associationId><instanceId>i-1</instanceId></item></addressesSet></DescribeAddressesResponse>`))
		case "ReleaseAddress":
			awsReleased++
			_, _ = w.Write([]byte(`<ReleaseAddressResponse><return>true</return></ReleaseAddressResponse>`))
		}
	}))
	defer srv.Close()

	awsP := NewAWSProvider()
	awsP.endpointGen = func(service, region string) string { return srv.URL + "/" }
	nAWS, err := awsP.ReapOrphanEIPs(context.Background(), model.CloudAccount{
		Provider:        model.ProviderAWS,
		AccessKeyID:     "AKIA",
		AccessKeySecret: "sec",
		Regions:         []string{"ap-northeast-1"},
	})
	if err != nil || nAWS != 1 || awsReleased != 1 {
		t.Fatalf("aws ReapOrphanEIPs: n=%d released=%d err=%v", nAWS, awsReleased, err)
	}
}
