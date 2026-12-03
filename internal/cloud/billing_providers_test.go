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
