package cloud

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"phantomrelay/internal/model"
)

// ==================== Aliyun Pricing & Official Billing ====================

// QuoteInstancePrice fetches a live hourly compute price from Aliyun ECS DescribePrice
// (with Spot fallback via CheckSpotEligibility).
func (p *AliyunProvider) QuoteInstancePrice(ctx context.Context, acc model.CloudAccount, region string, isSpot bool) (*InstancePriceQuote, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return nil, fmt.Errorf("missing aliyun credentials")
	}
	if region == "" {
		region = firstRegionOrDefault(acc.Regions, "cn-hongkong")
	}
	instType := strings.TrimSpace(acc.InstanceType)
	if instType == "" {
		instType = "ecs.t6-c1m1.large"
	}
	bw := acc.BandwidthLimitMbps
	if bw <= 0 {
		bw = 50
	}

	params := map[string]string{
		"Action":                  "DescribePrice",
		"RegionId":                region,
		"ResourceType":            "instance",
		"InstanceType":            instType,
		"PriceUnit":               "Hour",
		"Period":                  "1",
		"InternetChargeType":      "PayByTraffic",
		"InternetMaxBandwidthOut": strconv.Itoa(bw),
	}
	if isSpot {
		params["SpotStrategy"] = "SpotAsPriceGo"
	}

	var resp struct {
		PriceInfo struct {
			Price struct {
				OriginalPrice float64 `json:"OriginalPrice"`
				TradePrice    float64 `json:"TradePrice"`
				Currency      string  `json:"Currency"`
			} `json:"Price"`
		} `json:"PriceInfo"`
	}
	if err := p.callRPC(ctx, "https://ecs.aliyuncs.com/", "2014-05-26", acc, params, &resp); err == nil {
		price := resp.PriceInfo.Price.TradePrice
		if price <= 0 {
			price = resp.PriceInfo.Price.OriginalPrice
		}
		if price > 0 {
			cur := resp.PriceInfo.Price.Currency
			if cur == "" {
				cur = "CNY"
			}
			cny := price
			if strings.EqualFold(cur, "USD") {
				cny = price * DefaultUSDToCNY
			}
			return &InstancePriceQuote{
				HourlyPriceCNY: cny,
				OriginalPrice:  price,
				Currency:       cur,
				Source:         "aliyun-ecs-describe-price",
			}, nil
		}
	}

	if isSpot {
		if spot, err := p.CheckSpotEligibility(ctx, acc, region); err == nil && spot != nil && spot.SpotPrice != nil && *spot.SpotPrice > 0 {
			cur := spot.Currency
			if cur == "" {
				cur = "CNY"
			}
			cny := *spot.SpotPrice
			if strings.EqualFold(cur, "USD") {
				cny = cny * DefaultUSDToCNY
			}
			return &InstancePriceQuote{
				HourlyPriceCNY: cny,
				OriginalPrice:  *spot.SpotPrice,
				Currency:       cur,
				Source:         "aliyun-ecs-spot-price",
			}, nil
		}
	}
	return nil, fmt.Errorf("aliyun live price unavailable for %s/%s", region, instType)
}

// FetchCloudBilling queries Aliyun BSS QueryAccountBalance + QueryAccountBill (monthly & daily).
func (p *AliyunProvider) FetchCloudBilling(ctx context.Context, acc model.CloudAccount, billingCycle string) (*model.CloudBillSnapshot, error) {
	now := time.Now()
	if billingCycle == "" {
		billingCycle = now.Format("2006-01")
	}
	snap := &model.CloudBillSnapshot{
		AccountID:    acc.ID,
		AccountName:  acc.Name,
		Provider:     model.ProviderAliyun,
		Currency:     "CNY",
		BillingCycle: billingCycle,
		Source:       "aliyun-bss",
		SyncedAt:     now,
	}
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		snap.Error = "AccessKey ID / Secret 不能为空"
		return snap, nil
	}

	var errs []string

	// 1. Real-time account balance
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
		errs = append(errs, "余额查询失败: "+err.Error())
	} else {
		if balResp.Data.Currency != "" {
			snap.Currency = balResp.Data.Currency
		}
		if v, err := parseAmountString(balResp.Data.AvailableAmount); err == nil {
			snap.AvailableBalance = &v
		}
		if v, err := parseAmountString(balResp.Data.AvailableCashAmount); err == nil {
			snap.CashBalance = &v
		}
	}

	// 2. Official monthly bill via QueryAccountBill
	var billResp struct {
		Data struct {
			Items struct {
				Item []struct {
					PretaxAmount float64 `json:"PretaxAmount"`
					Currency     string  `json:"Currency"`
				} `json:"Item"`
			} `json:"Items"`
		} `json:"Data"`
	}
	if err := p.callRPC(ctx, "https://business.aliyuncs.com/", "2017-12-14", acc, map[string]string{
		"Action":           "QueryAccountBill",
		"BillingCycle":     billingCycle,
		"IsGroupByProduct": "false",
		"Granularity":      "MONTHLY",
	}, &billResp); err != nil {
		errs = append(errs, "月账单查询失败(需 AliyunBSSReadOnlyAccess): "+err.Error())
	} else {
		var total float64
		for _, item := range billResp.Data.Items.Item {
			total += item.PretaxAmount
			if item.Currency != "" {
				snap.Currency = item.Currency
			}
		}
		snap.MonthOfficialCost = total
		if strings.EqualFold(snap.Currency, "USD") {
			snap.MonthOfficialCostCNY = total * DefaultUSDToCNY
		} else {
			snap.MonthOfficialCostCNY = total
		}
	}

	// 3. Best-effort today's official bill
	var dayResp struct {
		Data struct {
			Items struct {
				Item []struct {
					PretaxAmount float64 `json:"PretaxAmount"`
				} `json:"Item"`
			} `json:"Items"`
		} `json:"Data"`
	}
	if err := p.callRPC(ctx, "https://business.aliyuncs.com/", "2017-12-14", acc, map[string]string{
		"Action":           "QueryAccountBill",
		"BillingCycle":     billingCycle,
		"BillingDate":      now.Format("2006-01-02"),
		"IsGroupByProduct": "false",
		"Granularity":      "DAILY",
	}, &dayResp); err == nil {
		var todayTotal float64
		for _, item := range dayResp.Data.Items.Item {
			todayTotal += item.PretaxAmount
		}
		if strings.EqualFold(snap.Currency, "USD") {
			snap.TodayOfficialCostCNY = todayTotal * DefaultUSDToCNY
		} else {
			snap.TodayOfficialCostCNY = todayTotal
		}
	}

	if len(errs) > 0 {
		snap.Error = strings.Join(errs, "；")
	}
	return snap, nil
}

// ==================== Tencent Cloud Pricing & Official Billing ====================

// QuoteInstancePrice fetches live CVM hourly compute & traffic unit price via InquiryPriceRunInstances.
func (p *TencentProvider) QuoteInstancePrice(ctx context.Context, acc model.CloudAccount, region string, isSpot bool) (*InstancePriceQuote, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return nil, fmt.Errorf("missing tencent credentials")
	}
	if region == "" {
		region = firstRegionOrDefault(acc.Regions, "ap-hongkong")
	}
	instType := strings.TrimSpace(acc.InstanceType)
	if instType == "" {
		instType = "S5.SMALL1"
	}
	chargeType := "POSTPAID_BY_HOUR"
	if isSpot {
		chargeType = "SPOTPAID"
	}
	bw := acc.BandwidthLimitMbps
	if bw <= 0 {
		bw = 50
	}

	payload := map[string]any{
		"InstanceChargeType": chargeType,
		"InstanceType":       instType,
		"InternetAccessible": map[string]any{
			"InternetChargeType":      "TRAFFIC_POSTPAID_BY_HOUR",
			"InternetMaxBandwidthOut": bw,
			"PublicIpAssigned":        true,
		},
		"InstanceCount": 1,
	}
	if strings.TrimSpace(acc.ImageID) != "" {
		payload["ImageId"] = strings.TrimSpace(acc.ImageID)
	}

	var resp struct {
		Response struct {
			Price struct {
				InstancePrice struct {
					UnitPrice         float64 `json:"UnitPrice"`
					UnitPriceDiscount float64 `json:"UnitPriceDiscount"`
				} `json:"InstancePrice"`
				BandwidthPrice struct {
					UnitPrice         float64 `json:"UnitPrice"`
					UnitPriceDiscount float64 `json:"UnitPriceDiscount"`
				} `json:"BandwidthPrice"`
			} `json:"Price"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "cvm", "cvm.tencentcloudapi.com", "2017-03-12", "InquiryPriceRunInstances", region, acc, payload, &resp); err == nil {
		unit := resp.Response.Price.InstancePrice.UnitPriceDiscount
		if unit <= 0 {
			unit = resp.Response.Price.InstancePrice.UnitPrice
		}
		bwUnit := resp.Response.Price.BandwidthPrice.UnitPriceDiscount
		if bwUnit <= 0 {
			bwUnit = resp.Response.Price.BandwidthPrice.UnitPrice
		}
		if unit > 0 {
			return &InstancePriceQuote{
				HourlyPriceCNY:       unit,
				OriginalPrice:        unit,
				Currency:             "CNY",
				TrafficPriceCNYPerGB: bwUnit,
				Source:               "tencent-cvm-inquiry-price",
			}, nil
		}
	}

	if isSpot {
		if spot, err := p.CheckSpotEligibility(ctx, acc, region); err == nil && spot != nil && spot.SpotPrice != nil && *spot.SpotPrice > 0 {
			return &InstancePriceQuote{
				HourlyPriceCNY: *spot.SpotPrice,
				OriginalPrice:  *spot.SpotPrice,
				Currency:       "CNY",
				Source:         "tencent-cvm-spot-price",
			}, nil
		}
	}
	return nil, fmt.Errorf("tencent live price unavailable for %s/%s", region, instType)
}

// FetchCloudBilling queries Tencent Cloud Billing DescribeAccountBalance + DescribeBillSummaryByProduct.
func (p *TencentProvider) FetchCloudBilling(ctx context.Context, acc model.CloudAccount, billingCycle string) (*model.CloudBillSnapshot, error) {
	now := time.Now()
	if billingCycle == "" {
		billingCycle = now.Format("2006-01")
	}
	snap := &model.CloudBillSnapshot{
		AccountID:    acc.ID,
		AccountName:  acc.Name,
		Provider:     model.ProviderTencent,
		Currency:     "CNY",
		BillingCycle: billingCycle,
		Source:       "tencent-billing",
		SyncedAt:     now,
	}
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		snap.Error = "SecretId / SecretKey 不能为空"
		return snap, nil
	}

	var errs []string

	// 1. Account balance (fen -> CNY)
	var balResp struct {
		Response struct {
			Balance            float64 `json:"Balance"`
			RealBalance        float64 `json:"RealBalance"`
			CashAccountBalance float64 `json:"CashAccountBalance"`
			FreezeAmount       float64 `json:"FreezeAmount"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "billing", "billing.tencentcloudapi.com", "2018-07-09", "DescribeAccountBalance", "", acc, map[string]any{}, &balResp); err != nil {
		errs = append(errs, "余额查询失败: "+err.Error())
	} else {
		avail := balResp.Response.RealBalance / 100.0
		if avail == 0 && balResp.Response.Balance != 0 {
			avail = balResp.Response.Balance / 100.0
		}
		cash := balResp.Response.CashAccountBalance / 100.0
		freeze := balResp.Response.FreezeAmount / 100.0
		snap.AvailableBalance = &avail
		snap.CashBalance = &cash
		snap.FreezeAmount = &freeze
	}

	// 2. Official monthly bill summary
	beginTime := billingCycle + "-01 00:00:00"
	endTime := now.Format("2006-01-02 15:04:05")
	var sumResp struct {
		Response struct {
			SummaryTotal struct {
				RealTotalCost string `json:"RealTotalCost"`
				TotalCost     string `json:"TotalCost"`
			} `json:"SummaryTotal"`
		} `json:"Response"`
	}
	if err := p.callTC3(ctx, "billing", "billing.tencentcloudapi.com", "2018-07-09", "DescribeBillSummaryByProduct", "", acc, map[string]any{
		"BeginTime": beginTime,
		"EndTime":   endTime,
	}, &sumResp); err != nil {
		errs = append(errs, "月账单查询失败(需 QcloudFinanceBillReadOnlyAccess): "+err.Error())
	} else {
		rawCost := strings.TrimSpace(sumResp.Response.SummaryTotal.RealTotalCost)
		if rawCost == "" {
			rawCost = strings.TrimSpace(sumResp.Response.SummaryTotal.TotalCost)
		}
		if v, err := parseAmountString(rawCost); err == nil {
			snap.MonthOfficialCost = v
			snap.MonthOfficialCostCNY = v
		}
	}

	if len(errs) > 0 {
		snap.Error = strings.Join(errs, "；")
	}
	return snap, nil
}

// ==================== AWS Pricing & Cost Explorer Official Billing ====================

// QuoteInstancePrice fetches live AWS EC2 Spot hourly price via DescribeSpotPriceHistory (free API).
func (p *AWSProvider) QuoteInstancePrice(ctx context.Context, acc model.CloudAccount, region string, isSpot bool) (*InstancePriceQuote, error) {
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		return nil, fmt.Errorf("missing aws credentials")
	}
	if region == "" {
		region = firstRegionOrDefault(acc.Regions, "ap-northeast-1")
	}
	spot, err := p.CheckSpotEligibility(ctx, acc, region)
	if err == nil && spot != nil && spot.SpotPrice != nil && *spot.SpotPrice > 0 {
		usd := *spot.SpotPrice
		return &InstancePriceQuote{
			HourlyPriceCNY: usd * DefaultUSDToCNY,
			OriginalPrice:  usd,
			Currency:       "USD",
			Source:         "aws-ec2-spot-price",
		}, nil
	}
	return nil, fmt.Errorf("aws live price unavailable for %s", region)
}

// FetchCloudBilling queries AWS Cost Explorer GetCostAndUsage for month-to-date UnblendedCost.
// Invoked only on explicit user sync (AWS charges $0.01 per Cost Explorer API request).
func (p *AWSProvider) FetchCloudBilling(ctx context.Context, acc model.CloudAccount, billingCycle string) (*model.CloudBillSnapshot, error) {
	now := time.Now().UTC()
	if billingCycle == "" {
		billingCycle = now.Format("2006-01")
	}
	snap := &model.CloudBillSnapshot{
		AccountID:    acc.ID,
		AccountName:  acc.Name,
		Provider:     model.ProviderAWS,
		Currency:     "USD",
		BillingCycle: billingCycle,
		Source:       "aws-ce",
		SyncedAt:     time.Now(),
	}
	if strings.TrimSpace(acc.AccessKeyID) == "" || strings.TrimSpace(acc.AccessKeySecret) == "" {
		snap.Error = "Access Key ID / Secret Access Key 不能为空"
		return snap, nil
	}

	startDate := billingCycle + "-01"
	endDate := now.AddDate(0, 0, 1).Format("2006-01-02")

	reqPayload := map[string]any{
		"TimePeriod": map[string]string{
			"Start": startDate,
			"End":   endDate,
		},
		"Granularity": "MONTHLY",
		"Metrics":     []string{"UnblendedCost"},
	}

	var ceResp struct {
		ResultsByTime []struct {
			Total map[string]struct {
				Amount string `json:"Amount"`
				Unit   string `json:"Unit"`
			} `json:"Total"`
		} `json:"ResultsByTime"`
	}
	if err := p.callJSONTarget(ctx, "ce", "us-east-1", "AWSInsightsIndexService.GetCostAndUsage", acc, reqPayload, &ceResp); err != nil {
		snap.Error = "Cost Explorer 查询失败(需 ce:GetCostAndUsage 权限并开启 Cost Explorer): " + err.Error()
		return snap, nil
	}

	var totalUSD float64
	for _, r := range ceResp.ResultsByTime {
		if m, ok := r.Total["UnblendedCost"]; ok {
			if m.Unit != "" {
				snap.Currency = m.Unit
			}
			if v, err := parseAmountString(m.Amount); err == nil {
				totalUSD += v
			}
		}
	}
	snap.MonthOfficialCost = totalUSD
	if strings.EqualFold(snap.Currency, "CNY") {
		snap.MonthOfficialCostCNY = totalUSD
	} else {
		snap.MonthOfficialCostCNY = totalUSD * DefaultUSDToCNY
	}
	return snap, nil
}

func (p *AWSProvider) callJSONTarget(ctx context.Context, service, region, target string, acc model.CloudAccount, payload any, out any) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint, host, signRegion := p.endpointFor(service, region)
	if p.endpointGen == nil && service == "ce" {
		host = "ce.us-east-1.amazonaws.com"
		endpoint = "https://" + host + "/"
		signRegion = "us-east-1"
	}

	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	contentType := "application/x-amz-json-1.1"

	payloadHash := sha256Hex(bodyBytes)
	canonicalHeaders := fmt.Sprintf("content-type:%s\nhost:%s\nx-amz-date:%s\nx-amz-target:%s\n", contentType, host, amzDate, target)
	signedHeaders := "content-type;host;x-amz-date;x-amz-target"
	canonicalRequest := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s",
		http.MethodPost, "/", "", canonicalHeaders, signedHeaders, payloadHash)

	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, signRegion, service)
	stringToSign := fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%s",
		amzDate, credentialScope, sha256Hex([]byte(canonicalRequest)))

	kDate := hmacSHA256([]byte("AWS4"+acc.AccessKeySecret), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(signRegion))
	kService := hmacSHA256(kRegion, []byte(service))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		acc.AccessKeyID, credentialScope, signedHeaders, signature)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Target", target)
	req.Header.Set("Authorization", authHeader)

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode >= 300 {
		var errObj struct {
			Type    string `json:"__type"`
			Message string `json:"message"`
			MsgCap  string `json:"Message"`
		}
		if json.Unmarshal(raw, &errObj) == nil && (errObj.Message != "" || errObj.MsgCap != "") {
			msg := errObj.Message
			if msg == "" {
				msg = errObj.MsgCap
			}
			return fmt.Errorf("%s: %s", errObj.Type, msg)
		}
		return fmt.Errorf("aws %s error (%d): %s", service, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode aws %s response: %w", service, err)
		}
	}
	return nil
}
