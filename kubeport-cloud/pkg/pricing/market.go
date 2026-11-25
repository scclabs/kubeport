// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package pricing

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultAzureRetailPricesURL = "https://prices.azure.com/api/retail/prices"
	defaultRunPodGraphQLURL     = "https://api.runpod.io/graphql"
	defaultSkyPilotCatalogBase  = "https://raw.githubusercontent.com/skypilot-org/skypilot-catalog/master/catalogs/v8"
	defaultFXPrimaryURL         = "https://api.frankfurter.dev/v1/latest?base=USD&symbols=CNY"
	defaultFXSecondaryURL       = "https://open.er-api.com/v6/latest/USD"

	fallbackUSDToCNY   = 7.20
	maxMarketBodyBytes = 4 << 20
	defaultMarketTTL   = 15 * time.Minute
)

// MarketChannelStatus reports the outcome of querying a single public or
// custom pricing data channel.
type MarketChannelStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok" | "error" | "skipped"
	Quotes int    `json:"quotes"`
	URL    string `json:"url,omitempty"`
	Error  string `json:"error,omitempty"`
}

// MarketQuote captures one reference hourly price quote observed from a
// pricing channel (per GPU or per vCPU).
type MarketQuote struct {
	Provider     string  `json:"provider"`
	UnitPrice    float64 `json:"unitPrice"`
	Currency     string  `json:"currency"`
	RawUnitPrice string  `json:"rawUnitPrice,omitempty"`
	RawSpec      string  `json:"rawSpec,omitempty"`
}

// MarketSnapshot holds aggregated public cloud GPU/CPU market pricing for a
// target currency.
type MarketSnapshot struct {
	Currency           string                   `json:"currency"`
	FXRate             float64                  `json:"fxRate"`
	FXSource           string                   `json:"fxSource"`
	FetchedAt          time.Time                `json:"fetchedAt"`
	Channels           []MarketChannelStatus    `json:"channels"`
	GPUQuotes          map[string][]MarketQuote `json:"gpuQuotes,omitempty"`
	CPUQuotes          []MarketQuote            `json:"cpuQuotes,omitempty"`
	StorageQuote       *MarketQuote             `json:"storageQuote,omitempty"`
	CustomGPUQuotes    map[string]MarketQuote   `json:"-"`
	CustomCPUQuote     *MarketQuote             `json:"-"`
	CustomStorageQuote *MarketQuote             `json:"-"`
}

type marketPricingClient struct {
	customFeedURL   string
	azureURL        string
	runpodURL       string
	skypilotBaseURL string
	fxPrimaryURL    string
	fxSecondaryURL  string
	httpClient      *http.Client
	cacheTTL        time.Duration

	mu    sync.RWMutex
	cache map[string]*MarketSnapshot
}

func newMarketPricingClient(customFeedURL string) *marketPricingClient {
	return &marketPricingClient{
		customFeedURL:   strings.TrimSpace(customFeedURL),
		azureURL:        defaultAzureRetailPricesURL,
		runpodURL:       defaultRunPodGraphQLURL,
		skypilotBaseURL: defaultSkyPilotCatalogBase,
		fxPrimaryURL:    defaultFXPrimaryURL,
		fxSecondaryURL:  defaultFXSecondaryURL,
		httpClient:      &http.Client{Timeout: 8 * time.Second},
		cacheTTL:        defaultMarketTTL,
		cache:           map[string]*MarketSnapshot{},
	}
}

// Fetch gathers mainstream public cloud GPU/CPU prices concurrently and converts
// USD quotes into currency ("CNY" or "USD"). Results are cached for cacheTTL
// unless refresh is true.
func (c *marketPricingClient) Fetch(ctx context.Context, currency string, refresh bool) *MarketSnapshot {
	targetCurrency := strings.ToUpper(strings.TrimSpace(currency))
	if targetCurrency != "USD" {
		targetCurrency = "CNY"
	}

	if !refresh {
		c.mu.RLock()
		if cached, ok := c.cache[targetCurrency]; ok && time.Since(cached.FetchedAt) < c.cacheTTL {
			c.mu.RUnlock()
			return cached
		}
		c.mu.RUnlock()
	}

	fetchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	fxRate, fxSource := c.fetchFXRate(fetchCtx, targetCurrency)

	snap := &MarketSnapshot{
		Currency:        targetCurrency,
		FXRate:          fxRate,
		FXSource:        fxSource,
		FetchedAt:       time.Now().UTC(),
		GPUQuotes:       map[string][]MarketQuote{},
		CustomGPUQuotes: map[string]MarketQuote{},
	}

	type channelResult struct {
		status       MarketChannelStatus
		gpu          map[string]MarketQuote
		cpu          *MarketQuote
		storage      *MarketQuote
		isCustomFeed bool
	}

	var tasks []func() channelResult
	if c.customFeedURL != "" {
		tasks = append(tasks, func() channelResult {
			st, gpus, cpu, storage := c.fetchCustomFeed(fetchCtx, targetCurrency, fxRate)
			return channelResult{status: st, gpu: gpus, cpu: cpu, storage: storage, isCustomFeed: true}
		})
	}
	if c.azureURL != "" {
		tasks = append(tasks, func() channelResult {
			st, gpus, cpu := c.fetchAzureRetail(fetchCtx, targetCurrency, fxRate)
			return channelResult{status: st, gpu: gpus, cpu: cpu}
		})
	}
	if c.runpodURL != "" {
		tasks = append(tasks, func() channelResult {
			st, gpus := c.fetchRunPod(fetchCtx, targetCurrency, fxRate)
			return channelResult{status: st, gpu: gpus}
		})
	}
	if c.skypilotBaseURL != "" {
		for _, provider := range []string{"shadeform", "lambda"} {
			p := provider
			tasks = append(tasks, func() channelResult {
				st, gpus, cpu := c.fetchSkyPilotProvider(fetchCtx, p, targetCurrency, fxRate)
				return channelResult{status: st, gpu: gpus, cpu: cpu}
			})
		}
	}

	results := make([]channelResult, len(tasks))
	var wg sync.WaitGroup
	for i, fn := range tasks {
		wg.Add(1)
		go func(idx int, run func() channelResult) {
			defer wg.Done()
			results[idx] = run()
		}(i, fn)
	}
	wg.Wait()

	for i := range results {
		res := &results[i]
		snap.Channels = append(snap.Channels, res.status)
		if res.isCustomFeed {
			for model, q := range res.gpu {
				snap.CustomGPUQuotes[model] = q
			}
			if res.cpu != nil {
				snap.CustomCPUQuote = res.cpu
			}
			if res.storage != nil {
				snap.CustomStorageQuote = res.storage
				snap.StorageQuote = res.storage
			}
			continue
		}
		for model, q := range res.gpu {
			snap.GPUQuotes[model] = append(snap.GPUQuotes[model], q)
		}
		if res.cpu != nil {
			snap.CPUQuotes = append(snap.CPUQuotes, *res.cpu)
		}
	}

	for model, quotes := range snap.GPUQuotes {
		sort.Slice(quotes, func(i, j int) bool { return quotes[i].Provider < quotes[j].Provider })
		snap.GPUQuotes[model] = quotes
	}
	sort.Slice(snap.CPUQuotes, func(i, j int) bool { return snap.CPUQuotes[i].Provider < snap.CPUQuotes[j].Provider })

	c.mu.Lock()
	c.cache[targetCurrency] = snap
	c.mu.Unlock()
	return snap
}

func (c *marketPricingClient) fetchFXRate(ctx context.Context, targetCurrency string) (fxRate float64, fxSource string) {
	if targetCurrency == "USD" {
		return 1.0, "native-usd"
	}

	fxCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	for _, src := range []struct {
		name string
		url  string
	}{
		{name: "frankfurter", url: c.fxPrimaryURL},
		{name: "open-er-api", url: c.fxSecondaryURL},
	} {
		if strings.TrimSpace(src.url) == "" {
			continue
		}
		body, err := c.doGET(fxCtx, src.url)
		if err != nil {
			continue
		}
		var parsed struct {
			Rates map[string]float64 `json:"rates"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			continue
		}
		if r := parsed.Rates["CNY"]; r > 1.0 && r < 30.0 {
			return math.Round(r*10000) / 10000, src.name
		}
	}
	return fallbackUSDToCNY, "fallback"
}

func (c *marketPricingClient) fetchCustomFeed(ctx context.Context, targetCurrency string, fxRate float64) (channelStatus MarketChannelStatus, gpuMap map[string]MarketQuote, cpuOut, storageOut *MarketQuote) {
	st := MarketChannelStatus{Name: "custom-feed", URL: c.customFeedURL}
	body, err := c.doGET(ctx, c.customFeedURL)
	if err != nil {
		st.Status = "error"
		st.Error = err.Error()
		return st, nil, nil, nil
	}

	var feed struct {
		Source            string             `json:"source"`
		Currency          string             `json:"currency"`
		GPU               map[string]float64 `json:"gpu"`
		CPUPerCore        *float64           `json:"cpuPerCore"`
		StoragePerGiBHour *float64           `json:"storagePerGiBHour"`
	}
	if err := json.Unmarshal(body, &feed); err != nil {
		st.Status = "error"
		st.Error = fmt.Sprintf("decode custom pricing feed: %v", err)
		return st, nil, nil, nil
	}

	feedName := strings.TrimSpace(feed.Source)
	if feedName == "" {
		feedName = "custom"
	}
	feedCurrency := strings.ToUpper(strings.TrimSpace(feed.Currency))
	if feedCurrency == "" {
		feedCurrency = "CNY"
	}

	provider := "custom-feed:" + feedName
	gpus := map[string]MarketQuote{}
	for rawModel, rawPrice := range feed.GPU {
		if rawPrice <= 0 {
			continue
		}
		model := canonicalGPUModel(rawModel)
		if model == "" {
			continue
		}
		converted := convertCurrency(rawPrice, feedCurrency, targetCurrency, fxRate)
		gpus[model] = MarketQuote{
			Provider:     provider,
			UnitPrice:    converted,
			Currency:     targetCurrency,
			RawUnitPrice: fmt.Sprintf("%s %s", formatMarketPrice(rawPrice), feedCurrency),
			RawSpec:      rawModel,
		}
		st.Quotes++
	}

	var cpuQuote *MarketQuote
	if feed.CPUPerCore != nil && *feed.CPUPerCore > 0 {
		converted := convertCurrency(*feed.CPUPerCore, feedCurrency, targetCurrency, fxRate)
		cpuQuote = &MarketQuote{
			Provider:     provider,
			UnitPrice:    converted,
			Currency:     targetCurrency,
			RawUnitPrice: fmt.Sprintf("%s %s", formatMarketPrice(*feed.CPUPerCore), feedCurrency),
			RawSpec:      "cpuPerCore",
		}
		st.Quotes++
	}

	var storageQuote *MarketQuote
	if feed.StoragePerGiBHour != nil && *feed.StoragePerGiBHour > 0 {
		converted := convertCurrency(*feed.StoragePerGiBHour, feedCurrency, targetCurrency, fxRate)
		storageQuote = &MarketQuote{
			Provider:     provider,
			UnitPrice:    converted,
			Currency:     targetCurrency,
			RawUnitPrice: fmt.Sprintf("%s %s", formatMarketPrice(*feed.StoragePerGiBHour), feedCurrency),
			RawSpec:      "storagePerGiBHour",
		}
		st.Quotes++
	}

	st.Status = "ok"
	return st, gpus, cpuQuote, storageQuote
}

func (c *marketPricingClient) fetchRunPod(ctx context.Context, targetCurrency string, fxRate float64) (channelStatus MarketChannelStatus, gpuMap map[string]MarketQuote) {
	st := MarketChannelStatus{Name: "runpod", URL: c.runpodURL}
	reqPayload := map[string]string{
		"query": `{ gpuTypes { id displayName memoryInGb communityPrice securePrice } }`,
	}
	rawReq, _ := json.Marshal(reqPayload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.runpodURL, bytes.NewReader(rawReq))
	if err != nil {
		st.Status = "error"
		st.Error = err.Error()
		return st, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "kubeport-apiserver/1.0")

	resp, err := c.httpClient.Do(req) // #nosec G107 -- configured public/mock RunPod endpoint
	if err != nil {
		st.Status = "error"
		st.Error = err.Error()
		return st, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		st.Status = "error"
		st.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return st, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMarketBodyBytes))
	if err != nil {
		st.Status = "error"
		st.Error = err.Error()
		return st, nil
	}

	var gql struct {
		Data struct {
			GPUTypes []struct {
				ID             string  `json:"id"`
				DisplayName    string  `json:"displayName"`
				MemoryInGb     int     `json:"memoryInGb"`
				CommunityPrice float64 `json:"communityPrice"`
				SecurePrice    float64 `json:"securePrice"`
			} `json:"gpuTypes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &gql); err != nil {
		st.Status = "error"
		st.Error = fmt.Sprintf("decode runpod response: %v", err)
		return st, nil
	}

	byModel := map[string][]struct {
		price float64
		label string
	}{}
	for _, g := range gql.Data.GPUTypes {
		upperID := strings.ToUpper(g.ID + " " + g.DisplayName)
		if strings.Contains(upperID, "UNKNOWN") || strings.Contains(upperID, "MIG") {
			continue
		}
		usd := g.SecurePrice
		if usd <= 0 {
			usd = g.CommunityPrice
		}
		if usd <= 0 {
			continue
		}
		model := canonicalGPUModel(g.ID + " " + g.DisplayName)
		if model == "" {
			continue
		}
		label := strings.TrimSpace(g.DisplayName)
		if label == "" {
			label = g.ID
		}
		byModel[model] = append(byModel[model], struct {
			price float64
			label string
		}{price: usd, label: label})
	}

	out := map[string]MarketQuote{}
	for model, entries := range byModel {
		vals := make([]float64, len(entries))
		for i, e := range entries {
			vals[i] = e.price
		}
		medUSD := medianFloat64(vals)
		converted := convertCurrency(medUSD, "USD", targetCurrency, fxRate)
		out[model] = MarketQuote{
			Provider:     "runpod",
			UnitPrice:    converted,
			Currency:     targetCurrency,
			RawUnitPrice: fmt.Sprintf("$%s/GPU·h", formatMarketPrice(medUSD)),
			RawSpec:      entries[0].label,
		}
		st.Quotes++
	}
	st.Status = "ok"
	return st, out
}

func (c *marketPricingClient) fetchAzureRetail(ctx context.Context, targetCurrency string, fxRate float64) (MarketChannelStatus, map[string]MarketQuote, *MarketQuote) {
	st := MarketChannelStatus{Name: "azure-retail", URL: c.azureURL}

	u, err := url.Parse(c.azureURL)
	if err != nil {
		st.Status = "error"
		st.Error = err.Error()
		return st, nil, nil
	}
	q := u.Query()
	q.Set("currencyCode", fmt.Sprintf("'%s'", targetCurrency))
	q.Set("$filter", "serviceName eq 'Virtual Machines' and priceType eq 'Consumption' and armRegionName eq 'eastus2' and (armSkuName eq 'Standard_ND96isr_H100_v5' or armSkuName eq 'Standard_ND96isr_H200_v5' or armSkuName eq 'Standard_NC24ads_A100_v4' or armSkuName eq 'Standard_NV36ads_A10_v5' or armSkuName eq 'Standard_NC6s_v3' or armSkuName eq 'Standard_NC4as_T4_v3' or armSkuName eq 'Standard_D4s_v5')")
	u.RawQuery = q.Encode()
	st.URL = u.String()

	body, err := c.doGET(ctx, st.URL)
	if err != nil {
		st.Status = "error"
		st.Error = err.Error()
		return st, nil, nil
	}

	var parsed struct {
		Items []struct {
			ArmSKUName   string  `json:"armSkuName"`
			ProductName  string  `json:"productName"`
			SKUName      string  `json:"skuName"`
			CurrencyCode string  `json:"currencyCode"`
			RetailPrice  float64 `json:"retailPrice"`
		} `json:"Items"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		st.Status = "error"
		st.Error = fmt.Sprintf("decode azure response: %v", err)
		return st, nil, nil
	}

	skuMap := map[string]struct {
		model   string
		divisor float64
		isCPU   bool
	}{
		"Standard_ND96isr_H100_v5": {model: "H100", divisor: 8},
		"Standard_ND96isr_H200_v5": {model: "H200", divisor: 8},
		"Standard_NC24ads_A100_v4": {model: "A100", divisor: 1},
		"Standard_NV36ads_A10_v5":  {model: "A10", divisor: 1},
		"Standard_NC6s_v3":         {model: "V100", divisor: 1},
		"Standard_NC4as_T4_v3":     {model: "T4", divisor: 1},
		"Standard_D4s_v5":          {divisor: 4, isCPU: true},
	}

	bestPerSKU := map[string]struct {
		price    float64
		currency string
	}{}
	for _, it := range parsed.Items {
		if it.RetailPrice <= 0 {
			continue
		}
		if strings.Contains(it.ProductName, "Windows") ||
			strings.Contains(it.SKUName, "Spot") ||
			strings.Contains(it.SKUName, "Low Priority") ||
			strings.Contains(it.SKUName, "Promo") {
			continue
		}
		if _, ok := skuMap[it.ArmSKUName]; !ok {
			continue
		}
		cur, exists := bestPerSKU[it.ArmSKUName]
		if !exists || it.RetailPrice < cur.price {
			itemCurrency := strings.ToUpper(strings.TrimSpace(it.CurrencyCode))
			if itemCurrency == "" {
				itemCurrency = targetCurrency
			}
			bestPerSKU[it.ArmSKUName] = struct {
				price    float64
				currency string
			}{price: it.RetailPrice, currency: itemCurrency}
		}
	}

	gpus := map[string]MarketQuote{}
	var cpuQuote *MarketQuote
	for sku, info := range skuMap {
		best, ok := bestPerSKU[sku]
		if !ok {
			continue
		}
		perUnit := best.price / info.divisor
		converted := convertCurrency(perUnit, best.currency, targetCurrency, fxRate)
		unitLabel := "GPU·h"
		if info.isCPU {
			unitLabel = "vCPU·h"
		}
		quote := MarketQuote{
			Provider:     "azure-retail",
			UnitPrice:    converted,
			Currency:     targetCurrency,
			RawUnitPrice: fmt.Sprintf("%s %s/%s", formatMarketPrice(perUnit), best.currency, unitLabel),
			RawSpec:      sku,
		}
		if info.isCPU {
			cpuQuote = &quote
		} else {
			gpus[info.model] = quote
		}
		st.Quotes++
	}
	st.Status = "ok"
	return st, gpus, cpuQuote
}

func (c *marketPricingClient) fetchSkyPilotProvider(ctx context.Context, provider, targetCurrency string, fxRate float64) (MarketChannelStatus, map[string]MarketQuote, *MarketQuote) {
	channelName := "skypilot-" + provider
	csvURL := strings.TrimRight(c.skypilotBaseURL, "/") + "/" + provider + "/vms.csv"
	st := MarketChannelStatus{Name: channelName, URL: csvURL}

	body, err := c.doGET(ctx, csvURL)
	if err != nil {
		st.Status = "error"
		st.Error = err.Error()
		return st, nil, nil
	}

	reader := csv.NewReader(bytes.NewReader(body))
	headers, err := reader.Read()
	if err != nil {
		st.Status = "error"
		st.Error = fmt.Sprintf("read csv header: %v", err)
		return st, nil, nil
	}

	colIdx := map[string]int{}
	for i, h := range headers {
		colIdx[strings.TrimSpace(h)] = i
	}
	accNameIdx, okAcc := colIdx["AcceleratorName"]
	accCntIdx, okCnt := colIdx["AcceleratorCount"]
	vcpuIdx, okVCPU := colIdx["vCPUs"]
	priceIdx, okPrice := colIdx["Price"]
	if !okAcc || !okCnt || !okVCPU || !okPrice {
		st.Status = "error"
		st.Error = "unexpected SkyPilot CSV columns"
		return st, nil, nil
	}

	gpuBuckets := map[string][]float64{}
	rawSpecName := map[string]string{}
	var cpuVals []float64

	for {
		rec, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || len(rec) <= maxIndex(accNameIdx, accCntIdx, vcpuIdx, priceIdx) {
			continue
		}
		priceUSD, err := strconv.ParseFloat(strings.TrimSpace(rec[priceIdx]), 64)
		if err != nil || priceUSD <= 0 {
			continue
		}

		accName := strings.TrimSpace(rec[accNameIdx])
		accCnt, _ := strconv.ParseFloat(strings.TrimSpace(rec[accCntIdx]), 64)
		if accName != "" && accCnt > 0 {
			model := canonicalGPUModel(accName)
			if model == "" {
				continue
			}
			gpuBuckets[model] = append(gpuBuckets[model], priceUSD/accCnt)
			if _, ok := rawSpecName[model]; !ok {
				rawSpecName[model] = accName
			}
			continue
		}

		if accName == "" && accCnt == 0 {
			vcpus, err := strconv.ParseFloat(strings.TrimSpace(rec[vcpuIdx]), 64)
			if err == nil && vcpus > 0 {
				cpuVals = append(cpuVals, priceUSD/vcpus)
			}
		}
	}

	gpus := map[string]MarketQuote{}
	for model, vals := range gpuBuckets {
		medUSD := medianFloat64(vals)
		converted := convertCurrency(medUSD, "USD", targetCurrency, fxRate)
		gpus[model] = MarketQuote{
			Provider:     channelName,
			UnitPrice:    converted,
			Currency:     targetCurrency,
			RawUnitPrice: fmt.Sprintf("$%s/GPU·h", formatMarketPrice(medUSD)),
			RawSpec:      rawSpecName[model],
		}
		st.Quotes++
	}

	var cpuQuote *MarketQuote
	if len(cpuVals) > 0 {
		medUSD := medianFloat64(cpuVals)
		converted := convertCurrency(medUSD, "USD", targetCurrency, fxRate)
		cpuQuote = &MarketQuote{
			Provider:     channelName,
			UnitPrice:    converted,
			Currency:     targetCurrency,
			RawUnitPrice: fmt.Sprintf("$%s/vCPU·h", formatMarketPrice(medUSD)),
			RawSpec:      "cpu-only median",
		}
		st.Quotes++
	}
	st.Status = "ok"
	return st, gpus, cpuQuote
}

func (c *marketPricingClient) doGET(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kubeport-apiserver/1.0")
	resp, err := c.httpClient.Do(req) // #nosec G107 -- configured public/mock pricing feed endpoint
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxMarketBodyBytes))
}

func maxIndex(vals ...int) int {
	m := 0
	for _, v := range vals {
		if v > m {
			m = v
		}
	}
	return m
}

func convertCurrency(val float64, fromCurrency, toCurrency string, usdToCNY float64) float64 {
	from := strings.ToUpper(strings.TrimSpace(fromCurrency))
	to := strings.ToUpper(strings.TrimSpace(toCurrency))
	if from == to || from == "" || to == "" {
		return val
	}
	rate := usdToCNY
	if rate <= 0 {
		rate = fallbackUSDToCNY
	}
	if from == "USD" && to == "CNY" {
		return val * rate
	}
	if from == "CNY" && to == "USD" {
		return val / rate
	}
	return val
}

func medianFloat64(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}

func trimDecimal(s string) string {
	if !strings.ContainsRune(s, '.') {
		return s
	}
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

func formatMarketPrice(v float64) string {
	if v <= 0 {
		return "0.00"
	}
	if v >= 1 {
		return fmt.Sprintf("%.2f", math.Round(v*100)/100)
	}
	s := trimDecimal(fmt.Sprintf("%.4f", v))
	if dot := strings.IndexByte(s, '.'); dot == -1 {
		return s + ".00"
	} else if len(s)-dot-1 < 2 {
		return s + "0"
	}
	return s
}

// canonicalGPUModel maps vendor/node/market GPU labels (including Kubernetes
// gpuType labels, RunPod IDs, SkyPilot AcceleratorNames, and flavor names) onto
// a normalized market lookup key.
func canonicalGPUModel(raw string) string {
	up := strings.ToUpper(strings.TrimSpace(raw))
	if up == "" {
		return ""
	}
	compact := strings.NewReplacer("-", "", "_", "", " ", "").Replace(up)

	switch {
	case strings.Contains(compact, "B300"):
		return "B300"
	case strings.Contains(compact, "B200"):
		return "B200"
	case strings.Contains(compact, "GH200"):
		return "GH200"
	case strings.Contains(compact, "H200"):
		return "H200"
	case strings.Contains(compact, "H800"):
		return "H800"
	case strings.Contains(compact, "H100"):
		return "H100"
	case strings.Contains(compact, "H20"):
		return "H20"
	case strings.Contains(compact, "A800"):
		return "A800"
	case strings.Contains(compact, "A100"):
		return "A100"
	case strings.Contains(compact, "910B") || strings.Contains(compact, "ASCEND910"):
		return "ASCEND910B"
	case strings.Contains(compact, "MI350"):
		return "MI350X"
	case strings.Contains(compact, "MI300"):
		return "MI300X"
	case strings.Contains(compact, "L40S"):
		return "L40S"
	case strings.Contains(compact, "L40"):
		return "L40"
	case strings.Contains(compact, "L20"):
		return "L20"
	case strings.Contains(compact, "RTXPRO6000") || strings.Contains(compact, "PRO6000"):
		return "RTXPRO6000"
	case strings.Contains(compact, "RTX6000ADA"):
		return "RTX6000ADA"
	case strings.Contains(compact, "RTXA6000"):
		return "RTXA6000"
	case strings.Contains(compact, "5090"):
		return "RTX5090"
	case strings.Contains(compact, "5080"):
		return "RTX5080"
	case strings.Contains(compact, "4090"):
		return "RTX4090"
	case strings.Contains(compact, "4080"):
		return "RTX4080"
	case strings.Contains(compact, "3090"):
		return "RTX3090"
	case strings.Contains(compact, "V100"):
		return "V100"
	case strings.Contains(compact, "A40"):
		return "A40"
	case hasAlnumToken(up, "T4"):
		return "T4"
	case strings.Contains(compact, "A10"):
		return "A10"
	case hasAlnumToken(up, "L4"):
		return "L4"
	}
	return ""
}

func hasAlnumToken(up, token string) bool {
	fields := strings.FieldsFunc(up, func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
	for _, f := range fields {
		if f == token {
			return true
		}
	}
	return false
}

type existingInstanceSpec struct {
	InstanceType   string `json:"instanceType"`
	DisplayName    string `json:"displayName,omitempty"`
	GPUType        string `json:"gpuType,omitempty"`
	GPUCount       int64  `json:"gpuCount,omitempty"`
	CPUCores       int64  `json:"cpuCores,omitempty"`
	Memory         string `json:"memory,omitempty"`
	IsResourceSpec bool   `json:"isResourceSpec,omitempty"`
}

type resolvedRefPrice struct {
	Metric         string
	UnitPrice      string
	Currency       string
	Source         string
	Description    string
	CanonicalModel string
	Quotes         []MarketQuote
}

var baselineGPUPricesCNY = map[string]float64{
	"B300":       78.00,
	"B200":       68.00,
	"GH200":      62.00,
	"H200":       60.00,
	"H100":       58.00,
	"H800":       58.00,
	"H20":        32.00,
	"A100":       28.00,
	"A800":       28.00,
	"ASCEND910B": 26.00,
	"MI350X":     38.00,
	"MI300X":     28.00,
	"L40S":       16.00,
	"L40":        16.00,
	"L20":        12.50,
	"RTXPRO6000": 22.00,
	"RTX6000ADA": 14.00,
	"V100":       14.00,
	"RTXA6000":   10.00,
	"A40":        9.50,
	"A10":        9.50,
	"L4":         6.00,
	"T4":         5.80,
	"RTX5090":    9.80,
	"RTX5080":    5.20,
	"RTX4090":    4.20,
	"RTX4080":    3.20,
	"RTX3090":    2.80,
}

func resolveReferencePrice(snap *MarketSnapshot, spec *existingInstanceSpec) resolvedRefPrice {
	currency := "CNY"
	fxRate := fallbackUSDToCNY
	fxNote := ""
	if snap != nil {
		if snap.Currency != "" {
			currency = snap.Currency
		}
		if snap.FXRate > 0 {
			fxRate = snap.FXRate
		}
		if currency == "CNY" && snap.FXRate > 0 {
			fxNote = fmt.Sprintf("（汇率 1 USD=%.2f CNY）", snap.FXRate)
		}
	}

	isGPU := spec != nil && (spec.GPUCount > 0 || strings.TrimSpace(spec.GPUType) != "")
	if isGPU {
		model := canonicalGPUModel(spec.GPUType)
		if model == "" {
			model = canonicalGPUModel(spec.InstanceType)
		}

		// 1. Custom enterprise JSON feed wins if configured and matched.
		if snap != nil && model != "" {
			if q, ok := snap.CustomGPUQuotes[model]; ok && q.UnitPrice > 0 {
				return resolvedRefPrice{
					Metric:         "gpu-hour",
					UnitPrice:      formatMarketPrice(q.UnitPrice),
					Currency:       currency,
					Source:         q.Provider,
					Description:    fmt.Sprintf("自定义定价源（%s · %s）%s", q.Provider, model, fxNote),
					CanonicalModel: model,
					Quotes:         []MarketQuote{q},
				}
			}
		}

		// 2. Live public market channels (Azure Retail Prices, RunPod, SkyPilot).
		if snap != nil && model != "" {
			if quotes := snap.GPUQuotes[model]; len(quotes) > 0 {
				vals := make([]float64, 0, len(quotes))
				providers := make([]string, 0, len(quotes))
				for _, q := range quotes {
					if q.UnitPrice > 0 {
						vals = append(vals, q.UnitPrice)
						providers = append(providers, q.Provider)
					}
				}
				if len(vals) > 0 {
					med := medianFloat64(vals)
					return resolvedRefPrice{
						Metric:         "gpu-hour",
						UnitPrice:      formatMarketPrice(med),
						Currency:       currency,
						Source:         "public-market:" + strings.Join(providers, "+"),
						Description:    fmt.Sprintf("公开云市场参考价（%s · %s 中位数）%s", strings.Join(providers, " / "), model, fxNote),
						CanonicalModel: model,
						Quotes:         append([]MarketQuote(nil), quotes...),
					}
				}
			}
		}

		// 3. Offline or China-only chip baseline fallback.
		cnyPrice := 18.00
		if base, ok := baselineGPUPricesCNY[model]; ok {
			cnyPrice = base
		}
		finalPrice := convertCurrency(cnyPrice, "CNY", currency, fxRate)
		label := model
		if label == "" {
			label = strings.TrimSpace(spec.GPUType)
			if label == "" {
				label = "GPU"
			}
		}
		return resolvedRefPrice{
			Metric:         "gpu-hour",
			UnitPrice:      formatMarketPrice(finalPrice),
			Currency:       currency,
			Source:         "baseline-fallback",
			Description:    fmt.Sprintf("离线基准参考价 · %s（可手动调整）", label),
			CanonicalModel: model,
		}
	}

	// CPU-only flavor resolution.
	if snap != nil && snap.CustomCPUQuote != nil && snap.CustomCPUQuote.UnitPrice > 0 {
		q := *snap.CustomCPUQuote
		return resolvedRefPrice{
			Metric:      "cpu-hour",
			UnitPrice:   formatMarketPrice(q.UnitPrice),
			Currency:    currency,
			Source:      q.Provider,
			Description: fmt.Sprintf("自定义定价源（%s · CPU 按核）%s", q.Provider, fxNote),
			Quotes:      []MarketQuote{q},
		}
	}
	if snap != nil && len(snap.CPUQuotes) > 0 {
		vals := make([]float64, 0, len(snap.CPUQuotes))
		providers := make([]string, 0, len(snap.CPUQuotes))
		for _, q := range snap.CPUQuotes {
			if q.UnitPrice > 0 {
				vals = append(vals, q.UnitPrice)
				providers = append(providers, q.Provider)
			}
		}
		if len(vals) > 0 {
			med := medianFloat64(vals)
			return resolvedRefPrice{
				Metric:      "cpu-hour",
				UnitPrice:   formatMarketPrice(med),
				Currency:    currency,
				Source:      "public-market:" + strings.Join(providers, "+"),
				Description: fmt.Sprintf("公开云市场参考价（%s · 通用 CPU 中位数）%s", strings.Join(providers, " / "), fxNote),
				Quotes:      append([]MarketQuote(nil), snap.CPUQuotes...),
			}
		}
	}

	finalCPU := convertCurrency(0.25, "CNY", currency, fxRate)
	return resolvedRefPrice{
		Metric:      "cpu-hour",
		UnitPrice:   formatMarketPrice(finalCPU),
		Currency:    currency,
		Source:      "baseline-fallback",
		Description: "离线基准参考价 · 通用 CPU 按核（可手动调整）",
	}
}

// MarketClient fetches and caches public/custom cloud pricing channels.
type MarketClient = marketPricingClient

// NewMarketClient builds a market pricing fetcher with an optional custom JSON/CSV feed URL.
func NewMarketClient(customFeedURL string) *MarketClient {
	return newMarketPricingClient(customFeedURL)
}

// InstanceSpec describes a compute flavor when resolving market reference prices.
type InstanceSpec = existingInstanceSpec

// ResolvedRefPrice is the computed market reference price for one InstanceSpec.
type ResolvedRefPrice = resolvedRefPrice

// ResolveReferencePrice derives a reference hourly price for spec from snap (or baseline fallback).
func ResolveReferencePrice(snap *MarketSnapshot, spec *InstanceSpec) ResolvedRefPrice {
	return resolveReferencePrice(snap, spec)
}
