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

package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

type listWalletsOutput struct {
	Body struct {
		Items []store.WalletRecord `json:"items"`
		Total int                  `json:"total"`
	}
}

type walletGetInput struct {
	Workspace string `path:"workspace"`
	Owner     string `query:"owner"`
}

type walletOutput struct {
	Body store.WalletRecord
}

type walletMutationInput struct {
	Workspace string `path:"workspace"`
	IdemKey   string `header:"Idempotency-Key"`
	Body      struct {
		Owner               string  `json:"owner,omitempty"`
		Currency            string  `json:"currency,omitempty"`
		Amount              string  `json:"amount" minLength:"1"`
		EntryID             string  `json:"entryId,omitempty"`
		Reason              string  `json:"reason,omitempty"`
		AllowOverdraft      bool    `json:"allowOverdraft,omitempty"`
		LowBalanceThreshold *string `json:"lowBalanceThreshold,omitempty"`
		PurchaseLimit       *string `json:"purchaseLimit,omitempty"`
		Suspended           *bool   `json:"suspended,omitempty"`
	}
}

type walletMutationOutput struct {
	Body struct {
		Wallet      store.WalletRecord       `json:"wallet"`
		Transaction *store.WalletTransaction `json:"transaction,omitempty"`
		Duplicate   bool                     `json:"duplicate,omitempty"`
	}
}

type walletTransferInput struct {
	Workspace string `path:"workspace"`
	IdemKey   string `header:"Idempotency-Key"`
	Body      struct {
		ToOwner string `json:"toOwner" minLength:"1"`
		Amount  string `json:"amount" minLength:"1"`
		EntryID string `json:"entryId,omitempty"`
		Reason  string `json:"reason,omitempty"`
	}
}

type walletTransferOutput struct {
	Body struct {
		From store.WalletRecord `json:"from"`
		To   store.WalletRecord `json:"to"`
	}
}

type walletTxInput struct {
	Workspace string `path:"workspace"`
	Owner     string `query:"owner"`
	Limit     int    `query:"limit"`
}

type walletTxOutput struct {
	Body struct {
		Items []store.WalletTransaction `json:"items"`
		Total int                       `json:"total"`
	}
}

type listPricingInput struct {
	Metric       string `query:"metric"`
	Cluster      string `query:"cluster"`
	ResourcePool string `query:"resourcePool"`
	InstanceType string `query:"instanceType"`
}

type listPricingOutput struct {
	Body struct {
		Items []pricing.Rule `json:"items"`
		Total int            `json:"total"`
	}
}

type upsertPricingInput struct {
	Action string `query:"action"`
	Body   struct {
		ID           string `json:"id,omitempty"`
		Metric       string `json:"metric,omitempty"`
		Cluster      string `json:"cluster,omitempty"`
		ResourcePool string `json:"resourcePool,omitempty"`
		InstanceType string `json:"instanceType,omitempty"`
		BillingMode  string `json:"billingMode,omitempty"`
		UnitPrice    string `json:"unitPrice,omitempty"`
		Currency     string `json:"currency,omitempty"`
		Description  string `json:"description,omitempty"`
		Refresh      bool   `json:"refresh,omitempty"`
	}
}

type pricingRuleOutput struct {
	Body pricing.Rule
}

type pricingSyncOutput struct {
	Body struct {
		ID           string                        `json:"id,omitempty"`
		Metric       string                        `json:"metric,omitempty"`
		Cluster      string                        `json:"cluster,omitempty"`
		ResourcePool string                        `json:"resourcePool,omitempty"`
		InstanceType string                        `json:"instanceType,omitempty"`
		BillingMode  string                        `json:"billingMode,omitempty"`
		UnitPrice    string                        `json:"unitPrice,omitempty"`
		Description  string                        `json:"description,omitempty"`
		Source       string                        `json:"source,omitempty"`
		Currency     string                        `json:"currency,omitempty"`
		FXRate       float64                       `json:"fxRate,omitempty"`
		FXSource     string                        `json:"fxSource,omitempty"`
		Channels     []pricing.MarketChannelStatus `json:"channels,omitempty"`
		Created      int                           `json:"created,omitempty"`
		Updated      int                           `json:"updated,omitempty"`
		Skipped      int                           `json:"skipped,omitempty"`
		SyncedRules  []pricing.Rule                `json:"syncedRules"`
		Items        []pricing.Rule                `json:"items"`
		Total        int                           `json:"total"`
		Snapshot     *pricing.MarketSnapshot       `json:"snapshot,omitempty"`
	}
}

type pricingIDInput struct {
	ID string `path:"id"`
}

type deletePricingOutput struct {
	Body struct {
		Deleted bool   `json:"deleted"`
		ID      string `json:"id"`
	}
}

type orderListOutput struct {
	Body struct {
		Items []order.Record `json:"items"`
		Total int            `json:"total"`
	}
}

type orderQuoteInput struct {
	Workspace string `path:"workspace"`
	Body      struct {
		Cluster      string `json:"cluster,omitempty"`
		InstanceType string `json:"instanceType" minLength:"1"`
		NodeCount    int32  `json:"nodeCount" minimum:"1"`
		DurationDays int32  `json:"durationDays" minimum:"1"`
		Mode         string `json:"mode,omitempty"`
		Payer        string `json:"payer,omitempty"`
		Owner        string `json:"owner,omitempty"`
	}
}

type orderQuoteOutput struct {
	Body order.Quote
}

type createOrderInput struct {
	Workspace string `path:"workspace"`
	IdemKey   string `header:"Idempotency-Key"`
	Body      struct {
		Cluster      string `json:"cluster,omitempty"`
		PoolName     string `json:"poolName,omitempty"`
		DisplayName  string `json:"displayName,omitempty"`
		Mode         string `json:"mode,omitempty"`
		InstanceType string `json:"instanceType" minLength:"1"`
		NodeCount    int32  `json:"nodeCount" minimum:"1"`
		DurationDays int32  `json:"durationDays" minimum:"1"`
		Payer        string `json:"payer,omitempty"`
		Owner        string `json:"owner,omitempty"`
		EntryID      string `json:"entryId,omitempty"`
	}
}

type orderOutput struct {
	Body order.Record
}

type orderIDInput struct {
	Workspace string `path:"workspace"`
	ID        string `path:"id"`
}

type renewOrderInput struct {
	Workspace string `path:"workspace"`
	ID        string `path:"id"`
	IdemKey   string `header:"Idempotency-Key"`
	Body      struct {
		AddDays int32  `json:"addDays" minimum:"1"`
		EntryID string `json:"entryId,omitempty"`
	}
}

type cancelOrderInput struct {
	Workspace string `path:"workspace"`
	ID        string `path:"id"`
	Body      struct {
		Reason string `json:"reason,omitempty"`
	}
}

type meteringQueryInput struct {
	Workspace string `path:"workspace"`
	Metric    string `query:"metric"`
	From      string `query:"from"`
	To        string `query:"to"`
	Limit     int    `query:"limit"`
}

type metricTotalItem struct {
	Metric   string `json:"metric"`
	Quantity string `json:"quantity"`
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	Records  int    `json:"records"`
}

type specUsageTotalItem struct {
	InstanceType string `json:"instanceType"`
	ResourcePool string `json:"resourcePool,omitempty"`
	Metric       string `json:"metric"`
	Quantity     string `json:"quantity"`
	UnitPrice    string `json:"unitPrice,omitempty"`
	Amount       string `json:"amount,omitempty"`
	Currency     string `json:"currency,omitempty"`
	Records      int    `json:"records"`
}

type clusterMeterItem struct {
	Cluster        string               `json:"cluster"`
	Totals         []metricTotalItem    `json:"totals,omitempty"`
	ByInstanceType []specUsageTotalItem `json:"byInstanceType,omitempty"`
	RecordCount    int                  `json:"recordCount"`
}

type meteringReportOutput struct {
	Body struct {
		Workspace      string                 `json:"workspace,omitempty"`
		From           string                 `json:"from,omitempty"`
		To             string                 `json:"to,omitempty"`
		TotalAmount    string                 `json:"totalAmount"`
		Currency       string                 `json:"currency"`
		Totals         []metricTotalItem      `json:"totals"`
		ByInstanceType []specUsageTotalItem   `json:"byInstanceType"`
		Clusters       []clusterMeterItem     `json:"clusters"`
		Charges        []store.BillingCharge  `json:"charges"`
		Records        []store.RawUsageRecord `json:"records"`
	}
}

func (s *Server) registerBillingRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listWallets",
		Method:      http.MethodGet,
		Path:        "/v1/wallets",
		Summary:     "List wallets across authorized workspaces",
		Tags:        []string{"Wallets"},
	}, func(ctx context.Context, in *struct {
		Workspace string `query:"workspace"`
	}) (*listWalletsOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		if in.Workspace != "" {
			if err := p.Authorize(in.Workspace); err != nil {
				return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", err.Error(), "")
			}
		}
		items, err := s.Store.ListWallets(ctx, in.Workspace)
		if err != nil {
			return nil, mapStoreError(err)
		}
		filtered := make([]store.WalletRecord, 0, len(items))
		for _, w := range items {
			if p.Authorize(w.Workspace) == nil {
				filtered = append(filtered, w)
			}
		}
		return &listWalletsOutput{Body: struct {
			Items []store.WalletRecord `json:"items"`
			Total int                  `json:"total"`
		}{Items: filtered, Total: len(filtered)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getWorkspaceWallet",
		Method:      http.MethodGet,
		Path:        "/v1/workspaces/{workspace}/wallet",
		Summary:     "Get a workspace wallet (or member sub-wallet with ?owner=)",
		Tags:        []string{"Wallets"},
	}, func(ctx context.Context, in *walletGetInput) (*walletOutput, error) {
		if _, err := requireWorkspace(ctx, in.Workspace); err != nil {
			return nil, err
		}
		w, err := s.Store.EnsureWallet(ctx, in.Workspace, strings.TrimSpace(in.Owner), "CNY")
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &walletOutput{Body: *w}, nil
	})

	for _, action := range []struct {
		opID    string
		suffix  string
		txType  string
		summary string
	}{
		{opID: "creditWorkspaceWallet", suffix: ":credit", txType: "credit", summary: "Credit funds into workspace or member wallet (platform_admin)"},
		{opID: "debitWorkspaceWallet", suffix: ":debit", txType: "debit", summary: "Debit funds from workspace or member wallet (platform_admin)"},
		{opID: "setWorkspaceWallet", suffix: ":set", txType: "set", summary: "Set wallet balance, thresholds, or suspension (platform_admin)"},
	} {
		act := action
		huma.Register(api, huma.Operation{
			OperationID: act.opID,
			Method:      http.MethodPost,
			Path:        "/v1/workspaces/{workspace}/wallet" + act.suffix,
			Summary:     act.summary,
			Tags:        []string{"Wallets"},
		}, func(ctx context.Context, in *walletMutationInput) (*walletMutationOutput, error) {
			p, err := requireAdmin(ctx)
			if err != nil {
				return nil, err
			}
			entryID := firstNonEmpty(in.Body.EntryID, in.IdemKey, randomEntryID(act.txType))
			w, tx, dup, err := s.Store.ApplyWalletEntry(ctx, store.ApplyWalletInput{
				Workspace:           in.Workspace,
				Owner:               strings.TrimSpace(in.Body.Owner),
				Currency:            firstNonEmpty(in.Body.Currency, "CNY"),
				Type:                act.txType,
				Amount:              strings.TrimSpace(in.Body.Amount),
				EntryID:             entryID,
				Reason:              in.Body.Reason,
				Operator:            p.Username,
				AllowOverdraft:      in.Body.AllowOverdraft,
				LowBalanceThreshold: in.Body.LowBalanceThreshold,
				PurchaseLimit:       in.Body.PurchaseLimit,
				Suspended:           in.Body.Suspended,
			})
			if err != nil {
				return nil, mapStoreError(err)
			}
			if in.Body.Owner == "" {
				s.syncWorkspaceWalletSuspension(ctx, in.Workspace, w)
			}
			s.aiGateway().InvalidateWalletCache(in.Workspace, strings.TrimSpace(in.Body.Owner))
			out := &walletMutationOutput{}
			out.Body.Wallet = *w
			out.Body.Transaction = tx
			out.Body.Duplicate = dup
			return out, nil
		})
	}

	huma.Register(api, huma.Operation{
		OperationID: "transferWorkspaceWallet",
		Method:      http.MethodPost,
		Path:        "/v1/workspaces/{workspace}/wallet:transfer",
		Summary:     "Allocate balance from workspace wallet to a member sub-wallet",
		Tags:        []string{"Wallets"},
	}, func(ctx context.Context, in *walletTransferInput) (*walletTransferOutput, error) {
		p, err := requireWorkspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		entryID := firstNonEmpty(in.Body.EntryID, in.IdemKey, randomEntryID("xfer"))
		from, to, err := s.Store.TransferWallet(ctx, in.Workspace, strings.TrimSpace(in.Body.ToOwner), strings.TrimSpace(in.Body.Amount), entryID, p.Username, in.Body.Reason)
		if err != nil {
			return nil, mapStoreError(err)
		}
		s.aiGateway().InvalidateWalletCache(in.Workspace, "")
		s.aiGateway().InvalidateWalletCache(in.Workspace, strings.TrimSpace(in.Body.ToOwner))
		out := &walletTransferOutput{}
		out.Body.From = *from
		out.Body.To = *to
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listWalletTransactions",
		Method:      http.MethodGet,
		Path:        "/v1/workspaces/{workspace}/wallet/transactions",
		Summary:     "List append-only ledger transactions for a workspace",
		Tags:        []string{"Wallets"},
	}, func(ctx context.Context, in *walletTxInput) (*walletTxOutput, error) {
		if _, err := requireWorkspace(ctx, in.Workspace); err != nil {
			return nil, err
		}
		items, err := s.Store.ListWalletTransactions(ctx, in.Workspace, strings.TrimSpace(in.Owner), in.Limit)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &walletTxOutput{Body: struct {
			Items []store.WalletTransaction `json:"items"`
			Total int                       `json:"total"`
		}{Items: items, Total: len(items)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listPricingRules",
		Method:      http.MethodGet,
		Path:        "/v1/pricing",
		Summary:     "List unit-pricing rules",
		Tags:        []string{"Pricing"},
	}, func(ctx context.Context, in *listPricingInput) (*listPricingOutput, error) {
		if _, err := requireAuth(ctx); err != nil {
			return nil, err
		}
		items, err := s.Store.ListPricingRules(ctx, in.Metric, in.Cluster, in.ResourcePool, in.InstanceType)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &listPricingOutput{Body: struct {
			Items []pricing.Rule `json:"items"`
			Total int            `json:"total"`
		}{Items: items, Total: len(items)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "upsertPricingOrSync",
		Method:      http.MethodPost,
		Path:        "/v1/pricing",
		Summary:     "Upsert a pricing rule or trigger market pricing sync (?action=sync)",
		Tags:        []string{"Pricing"},
	}, func(ctx context.Context, in *upsertPricingInput) (*pricingSyncOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		if strings.EqualFold(strings.TrimSpace(in.Action), "sync") {
			return s.syncMarketPricing(ctx, firstNonEmpty(in.Body.Currency, "CNY"), in.Body.Refresh)
		}
		if strings.TrimSpace(in.Body.Metric) == "" || strings.TrimSpace(in.Body.UnitPrice) == "" {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "metric and unitPrice are required", "")
		}
		rule, err := s.Store.UpsertPricingRule(ctx, pricing.Rule{
			ID:           in.Body.ID,
			Metric:       in.Body.Metric,
			Cluster:      in.Body.Cluster,
			ResourcePool: in.Body.ResourcePool,
			InstanceType: in.Body.InstanceType,
			BillingMode:  in.Body.BillingMode,
			UnitPrice:    in.Body.UnitPrice,
			Currency:     firstNonEmpty(in.Body.Currency, "CNY"),
			Description:  in.Body.Description,
		})
		if err != nil {
			return nil, mapStoreError(err)
		}
		out := &pricingSyncOutput{}
		out.Body.ID = rule.ID
		out.Body.Metric = rule.Metric
		out.Body.Cluster = rule.Cluster
		out.Body.ResourcePool = rule.ResourcePool
		out.Body.InstanceType = rule.InstanceType
		out.Body.BillingMode = rule.BillingMode
		out.Body.UnitPrice = rule.UnitPrice
		out.Body.Currency = rule.Currency
		out.Body.Description = rule.Description
		out.Body.SyncedRules = []pricing.Rule{*rule}
		out.Body.Items = []pricing.Rule{*rule}
		out.Body.Total = 1
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "syncMarketPricing",
		Method:      http.MethodPost,
		Path:        "/v1/pricing:sync",
		Summary:     "Fetch external/reference market pricing and populate default rules (platform_admin)",
		Tags:        []string{"Pricing"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			Currency string `json:"currency,omitempty"`
			Refresh  bool   `json:"refresh,omitempty"`
		}
	}) (*pricingSyncOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		return s.syncMarketPricing(ctx, firstNonEmpty(in.Body.Currency, "CNY"), in.Body.Refresh)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getPricingRule",
		Method:      http.MethodGet,
		Path:        "/v1/pricing/{id}",
		Summary:     "Read a pricing rule by ID",
		Tags:        []string{"Pricing"},
	}, func(ctx context.Context, in *pricingIDInput) (*pricingRuleOutput, error) {
		if _, err := requireAuth(ctx); err != nil {
			return nil, err
		}
		r, err := s.Store.GetPricingRule(ctx, in.ID)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &pricingRuleOutput{Body: *r}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "deletePricingRule",
		Method:      http.MethodDelete,
		Path:        "/v1/pricing/{id}",
		Summary:     "Delete a pricing rule (platform_admin)",
		Tags:        []string{"Pricing"},
	}, func(ctx context.Context, in *pricingIDInput) (*deletePricingOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		if err := s.Store.DeletePricingRule(ctx, in.ID); err != nil {
			return nil, mapStoreError(err)
		}
		out := &deletePricingOutput{}
		out.Body.Deleted = true
		out.Body.ID = in.ID
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listAllPoolOrders",
		Method:      http.MethodGet,
		Path:        "/v1/resourcePoolOrders",
		Summary:     "List dedicated/shared resource pool orders across authorized workspaces",
		Tags:        []string{"ResourcePoolOrders"},
	}, func(ctx context.Context, in *struct {
		Workspace string `query:"workspace"`
	}) (*orderListOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		if in.Workspace != "" {
			if err := p.Authorize(in.Workspace); err != nil {
				return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", err.Error(), "")
			}
		}
		orders, err := s.Store.ListPoolOrders(ctx, in.Workspace)
		if err != nil {
			return nil, mapStoreError(err)
		}
		filtered := make([]order.Record, 0, len(orders))
		for _, ord := range orders {
			if p.Authorize(ord.Workspace) == nil {
				filtered = append(filtered, ord)
			}
		}
		return &orderListOutput{Body: struct {
			Items []order.Record `json:"items"`
			Total int            `json:"total"`
		}{Items: filtered, Total: len(filtered)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listWorkspacePoolOrders",
		Method:      http.MethodGet,
		Path:        "/v1/workspaces/{workspace}/resourcePoolOrders",
		Summary:     "List resource pool orders in a workspace",
		Tags:        []string{"ResourcePoolOrders"},
	}, func(ctx context.Context, in *struct {
		Workspace string `path:"workspace"`
	}) (*orderListOutput, error) {
		if _, err := requireWorkspace(ctx, in.Workspace); err != nil {
			return nil, err
		}
		orders, err := s.Store.ListPoolOrders(ctx, in.Workspace)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &orderListOutput{Body: struct {
			Items []order.Record `json:"items"`
			Total int            `json:"total"`
		}{Items: orders, Total: len(orders)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "quotePoolOrder",
		Method:      http.MethodPost,
		Path:        "/v1/workspaces/{workspace}/resourcePoolOrders:quote",
		Summary:     "Price a whole-node resource pool reservation with live sellableNodes and wallet balance",
		Tags:        []string{"ResourcePoolOrders"},
	}, func(ctx context.Context, in *orderQuoteInput) (*orderQuoteOutput, error) {
		p, err := requireWorkspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		q, _, _, err := s.computeOrderQuote(ctx, p, in.Workspace, in.Body.Cluster, in.Body.InstanceType, in.Body.Mode, in.Body.Payer, in.Body.Owner, in.Body.NodeCount, in.Body.DurationDays)
		if err != nil {
			return nil, err
		}
		return &orderQuoteOutput{Body: q}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "createPoolOrder",
		Method:      http.MethodPost,
		Path:        "/v1/workspaces/{workspace}/resourcePoolOrders",
		Summary:     "Purchase a dedicated/SharedDevBox resource pool reservation (atomic wallet debit + durable outbox)",
		Tags:        []string{"ResourcePoolOrders"},
	}, func(ctx context.Context, in *createOrderInput) (*orderOutput, error) {
		p, err := requireWorkspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		q, cl, owner, err := s.computeOrderQuote(ctx, p, in.Workspace, in.Body.Cluster, in.Body.InstanceType, in.Body.Mode, in.Body.Payer, in.Body.Owner, in.Body.NodeCount, in.Body.DurationDays)
		if err != nil {
			return nil, err
		}
		if q.SellableNodes < in.Body.NodeCount {
			return nil, newAPIError(
				http.StatusConflict,
				"INSUFFICIENT_SELLABLE_NODES",
				fmt.Sprintf("requested %d nodes of %s on cluster %s, but only %d sellable idle nodes are available", in.Body.NodeCount, in.Body.InstanceType, cl.Name, q.SellableNodes),
				"reduce nodeCount, wait for nodes to drain, or choose another cluster",
			)
		}
		payer := order.PayerWorkspace
		if strings.EqualFold(in.Body.Payer, order.PayerMember) {
			payer = order.PayerMember
		}
		mode := firstNonEmpty(in.Body.Mode, order.ModeDedicated)
		entryID := firstNonEmpty(in.Body.EntryID, in.IdemKey, randomEntryID("order"))
		ordID := "ord-" + shortHash(in.Workspace+"-"+cl.Name+"-"+entryID)
		poolName := firstNonEmpty(in.Body.PoolName, order.OrderPoolName(ordID))
		w, err := s.Store.EnsureWallet(ctx, in.Workspace, owner, q.Currency)
		if err != nil {
			return nil, mapStoreError(err)
		}

		created, err := s.Store.CreatePoolOrderWithDebit(ctx, store.CreateOrderInput{
			Order: order.Record{
				ID:           ordID,
				Workspace:    in.Workspace,
				Cluster:      cl.Name,
				PoolName:     poolName,
				DisplayName:  in.Body.DisplayName,
				Mode:         mode,
				InstanceType: in.Body.InstanceType,
				NodeCount:    in.Body.NodeCount,
				DurationDays: in.Body.DurationDays,
				Payer:        payer,
				PayerName:    owner,
				WalletID:     w.ID,
				Currency:     q.Currency,
				UnitPrice:    q.UnitPrice,
				TotalPrice:   q.TotalPrice,
			},
			EntryID:       entryID,
			Operator:      p.Username,
			Reason:        fmt.Sprintf("reserve %dx %s for %dd on %s", in.Body.NodeCount, in.Body.InstanceType, in.Body.DurationDays, cl.Name),
			CheckLowLimit: true,
		})
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &orderOutput{Body: *created}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getPoolOrder",
		Method:      http.MethodGet,
		Path:        "/v1/workspaces/{workspace}/resourcePoolOrders/{id}",
		Summary:     "Read a resource pool order",
		Tags:        []string{"ResourcePoolOrders"},
	}, func(ctx context.Context, in *orderIDInput) (*orderOutput, error) {
		if _, err := requireWorkspace(ctx, in.Workspace); err != nil {
			return nil, err
		}
		ord, err := s.Store.GetPoolOrder(ctx, in.Workspace, in.ID)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &orderOutput{Body: *ord}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "renewPoolOrder",
		Method:      http.MethodPost,
		Path:        "/v1/workspaces/{workspace}/resourcePoolOrders/{id}:renew",
		Summary:     "Extend a resource pool reservation and debit wallet",
		Tags:        []string{"ResourcePoolOrders"},
	}, func(ctx context.Context, in *renewOrderInput) (*orderOutput, error) {
		p, err := requireWorkspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		ord, err := s.Store.GetPoolOrder(ctx, in.Workspace, in.ID)
		if err != nil {
			return nil, mapStoreError(err)
		}
		cl, err := s.Store.GetCluster(ctx, ord.Cluster)
		if err != nil {
			return nil, mapStoreError(err)
		}
		it, err := s.Client.GetInstanceType(ctx, cl, p, ord.InstanceType)
		if err != nil {
			return nil, mapStoreError(err)
		}
		metric := inferMetricFromInstance(it)
		addAmount, err := order.RenewAmount(it, metric, ord.UnitPrice, ord.NodeCount, in.Body.AddDays)
		if err != nil {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), "")
		}
		entryID := firstNonEmpty(in.Body.EntryID, in.IdemKey, randomEntryID("renew"))
		updated, err := s.Store.RenewPoolOrderWithDebit(ctx, in.Workspace, in.ID, in.Body.AddDays, addAmount, entryID, p.Username)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &orderOutput{Body: *updated}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cancelPoolOrder",
		Method:      http.MethodPost,
		Path:        "/v1/workspaces/{workspace}/resourcePoolOrders/{id}:cancel",
		Summary:     "Cancel a reservation, refund remaining whole hours, and release the cluster pool",
		Tags:        []string{"ResourcePoolOrders"},
	}, func(ctx context.Context, in *cancelOrderInput) (*orderOutput, error) {
		p, err := requireWorkspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		updated, err := s.Store.CancelPoolOrderWithRefund(ctx, in.Workspace, in.ID, p.Username, in.Body.Reason, time.Now().UTC())
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &orderOutput{Body: *updated}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listAllMetering",
		Method:      http.MethodGet,
		Path:        "/v1/metering",
		Summary:     "List physical usage records and rated billing charges across authorized workspaces",
		Tags:        []string{"Metering"},
	}, func(ctx context.Context, in *struct {
		Workspace string `query:"workspace"`
		Metric    string `query:"metric"`
		From      string `query:"from"`
		To        string `query:"to"`
		Limit     int    `query:"limit"`
	}) (*meteringReportOutput, error) {
		return s.queryMetering(ctx, in.Workspace, in.Metric, in.From, in.To, in.Limit)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listWorkspaceMetering",
		Method:      http.MethodGet,
		Path:        "/v1/workspaces/{workspace}/metering",
		Summary:     "List physical usage and rated spend for a workspace",
		Tags:        []string{"Metering"},
	}, func(ctx context.Context, in *meteringQueryInput) (*meteringReportOutput, error) {
		return s.queryMetering(ctx, in.Workspace, in.Metric, in.From, in.To, in.Limit)
	})
}

func (s *Server) queryMetering(ctx context.Context, ws, metric, fromStr, toStr string, limit int) (*meteringReportOutput, error) {
	p, err := requireAuth(ctx)
	if err != nil {
		return nil, err
	}
	if ws != "" {
		if err := p.Authorize(ws); err != nil {
			return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", err.Error(), "")
		}
	}
	fromT, err := parseOptionalTime(fromStr)
	if err != nil {
		return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), "")
	}
	toT, err := parseOptionalTime(toStr)
	if err != nil {
		return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), "")
	}
	charges, err := s.Store.ListBillingCharges(ctx, ws, fromT, toT, limit)
	if err != nil {
		return nil, mapStoreError(err)
	}
	records, err := s.Store.ListUsageRecords(ctx, ws, metric, fromT, toT, limit)
	if err != nil {
		return nil, mapStoreError(err)
	}
	filteredCharges := make([]store.BillingCharge, 0, len(charges))
	total := "0.00"
	currency := "CNY"
	chargeByRec := map[string]store.BillingCharge{}
	for _, ch := range charges {
		if p.Authorize(ch.Workspace) != nil {
			continue
		}
		if metric != "" && ch.Metric != metric {
			continue
		}
		filteredCharges = append(filteredCharges, ch)
		chargeByRec[ch.Cluster+"\x00"+ch.RecordID] = ch
		if ch.Currency != "" {
			currency = ch.Currency
		}
		if next, addErr := wallet.Add(total, ch.Amount); addErr == nil {
			total = next
		}
	}
	filteredRecords := make([]store.RawUsageRecord, 0, len(records))
	for _, r := range records {
		if p.Authorize(r.Workspace) == nil {
			filteredRecords = append(filteredRecords, r)
		}
	}

	metricQty := map[string]*big.Rat{}
	metricAmt := map[string]string{}
	metricCur := map[string]string{}
	metricCnt := map[string]int{}

	type specKey struct{ it, pool, metric string }
	specQty := map[specKey]*big.Rat{}
	specAmt := map[specKey]string{}
	specPrice := map[specKey]string{}
	specCur := map[specKey]string{}
	specCnt := map[specKey]int{}

	type clusterAcc struct {
		count  int
		mQty   map[string]*big.Rat
		mAmt   map[string]string
		mCur   map[string]string
		mCnt   map[string]int
		sQty   map[specKey]*big.Rat
		sAmt   map[specKey]string
		sPrice map[specKey]string
		sCur   map[specKey]string
		sCnt   map[specKey]int
	}
	clusterMap := map[string]*clusterAcc{}
	addRat := func(m map[string]*big.Rat, k, raw string) {
		q, ok := new(big.Rat).SetString(strings.TrimSpace(raw))
		if !ok {
			return
		}
		if m[k] == nil {
			m[k] = new(big.Rat)
		}
		m[k].Add(m[k], q)
	}
	addSpecRat := func(m map[specKey]*big.Rat, k specKey, raw string) {
		q, ok := new(big.Rat).SetString(strings.TrimSpace(raw))
		if !ok {
			return
		}
		if m[k] == nil {
			m[k] = new(big.Rat)
		}
		m[k].Add(m[k], q)
	}
	addMoney := func(m map[string]string, k, amt string) {
		cur := m[k]
		if cur == "" {
			cur = "0.00"
		}
		if next, addErr := wallet.Add(cur, amt); addErr == nil {
			m[k] = next
		}
	}

	for _, r := range filteredRecords {
		addRat(metricQty, r.Metric, r.Quantity)
		metricCnt[r.Metric]++
		sk := specKey{it: r.InstanceType, pool: r.ResourcePool, metric: r.Metric}
		addSpecRat(specQty, sk, r.Quantity)
		specCnt[sk]++

		ca := clusterMap[r.Cluster]
		if ca == nil {
			ca = &clusterAcc{
				mQty: map[string]*big.Rat{}, mAmt: map[string]string{}, mCur: map[string]string{}, mCnt: map[string]int{},
				sQty: map[specKey]*big.Rat{}, sAmt: map[specKey]string{}, sPrice: map[specKey]string{}, sCur: map[specKey]string{}, sCnt: map[specKey]int{},
			}
			clusterMap[r.Cluster] = ca
		}
		ca.count++
		addRat(ca.mQty, r.Metric, r.Quantity)
		ca.mCnt[r.Metric]++
		addSpecRat(ca.sQty, sk, r.Quantity)
		ca.sCnt[sk]++

		if ch, ok := chargeByRec[r.Cluster+"\x00"+r.RecordID]; ok {
			addMoney(metricAmt, r.Metric, ch.Amount)
			metricCur[r.Metric] = ch.Currency
			curSpec := specAmt[sk]
			if curSpec == "" {
				curSpec = "0.00"
			}
			if next, addErr := wallet.Add(curSpec, ch.Amount); addErr == nil {
				specAmt[sk] = next
			}
			specPrice[sk] = ch.UnitPrice
			specCur[sk] = ch.Currency

			addMoney(ca.mAmt, r.Metric, ch.Amount)
			ca.mCur[r.Metric] = ch.Currency
			curCA := ca.sAmt[sk]
			if curCA == "" {
				curCA = "0.00"
			}
			if next, addErr := wallet.Add(curCA, ch.Amount); addErr == nil {
				ca.sAmt[sk] = next
			}
			ca.sPrice[sk] = ch.UnitPrice
			ca.sCur[sk] = ch.Currency
		}
	}

	buildMetricTotals := func(mQty map[string]*big.Rat, mAmt, mCur map[string]string, mCnt map[string]int) []metricTotalItem {
		keys := make([]string, 0, len(mCnt))
		for k := range mCnt {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		res := make([]metricTotalItem, 0, len(keys))
		for _, k := range keys {
			qStr := "0.00"
			if mQty[k] != nil {
				qStr = wallet.Format(mQty[k])
			}
			res = append(res, metricTotalItem{
				Metric:   k,
				Quantity: qStr,
				Amount:   mAmt[k],
				Currency: mCur[k],
				Records:  mCnt[k],
			})
		}
		return res
	}
	buildSpecTotals := func(sQty map[specKey]*big.Rat, sAmt, sPrice, sCur map[specKey]string, sCnt map[specKey]int) []specUsageTotalItem {
		keys := make([]specKey, 0, len(sCnt))
		for k := range sCnt {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].it != keys[j].it {
				return keys[i].it < keys[j].it
			}
			if keys[i].pool != keys[j].pool {
				return keys[i].pool < keys[j].pool
			}
			return keys[i].metric < keys[j].metric
		})
		res := make([]specUsageTotalItem, 0, len(keys))
		for _, k := range keys {
			qStr := "0.00"
			if sQty[k] != nil {
				qStr = wallet.Format(sQty[k])
			}
			res = append(res, specUsageTotalItem{
				InstanceType: k.it,
				ResourcePool: k.pool,
				Metric:       k.metric,
				Quantity:     qStr,
				UnitPrice:    sPrice[k],
				Amount:       sAmt[k],
				Currency:     sCur[k],
				Records:      sCnt[k],
			})
		}
		return res
	}

	clusterKeys := make([]string, 0, len(clusterMap))
	for c := range clusterMap {
		clusterKeys = append(clusterKeys, c)
	}
	sort.Strings(clusterKeys)
	clustersOut := make([]clusterMeterItem, 0, len(clusterKeys))
	for _, c := range clusterKeys {
		ca := clusterMap[c]
		clustersOut = append(clustersOut, clusterMeterItem{
			Cluster:        c,
			Totals:         buildMetricTotals(ca.mQty, ca.mAmt, ca.mCur, ca.mCnt),
			ByInstanceType: buildSpecTotals(ca.sQty, ca.sAmt, ca.sPrice, ca.sCur, ca.sCnt),
			RecordCount:    ca.count,
		})
	}

	out := &meteringReportOutput{}
	out.Body.Workspace = ws
	out.Body.From = fromStr
	out.Body.To = toStr
	out.Body.TotalAmount = total
	out.Body.Currency = currency
	out.Body.Totals = buildMetricTotals(metricQty, metricAmt, metricCur, metricCnt)
	out.Body.ByInstanceType = buildSpecTotals(specQty, specAmt, specPrice, specCur, specCnt)
	out.Body.Clusters = clustersOut
	out.Body.Charges = filteredCharges
	out.Body.Records = filteredRecords
	return out, nil
}

func (s *Server) computeOrderQuote(
	ctx context.Context,
	p *auth.Principal,
	ws, clusterName, instType, mode, payer, owner string,
	nodeCount, durationDays int32,
) (order.Quote, *store.ClusterRecord, string, error) {
	if err := order.ValidateRequest(nodeCount, durationDays, mode); err != nil {
		return order.Quote{}, nil, "", newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), "")
	}
	cl, err := s.resolveSingleCluster(ctx, clusterName)
	if err != nil {
		return order.Quote{}, nil, "", err
	}
	it, err := s.Client.GetInstanceType(ctx, cl, p, instType)
	if err != nil {
		return order.Quote{}, nil, "", mapStoreError(err)
	}
	metric := inferMetricFromInstance(it)
	rules, err := s.Store.ListPricingRules(ctx, metric, "", "", "")
	if err != nil {
		return order.Quote{}, nil, "", mapStoreError(err)
	}
	matched := pricing.SelectRule(rules, pricing.Query{
		Metric:       metric,
		Cluster:      cl.Name,
		InstanceType: it.Name,
		BillingMode:  "subscription",
	})
	var unitPrice, currency string
	if matched != nil {
		unitPrice = matched.UnitPrice
		currency = matched.Currency
	} else {
		var gpus int64
		if it.Spec.GPU != nil {
			gpus = int64(*it.Spec.GPU)
		}
		ref := pricing.ResolveReferencePrice(nil, &pricing.InstanceSpec{
			InstanceType:   it.Name,
			DisplayName:    it.Spec.DisplayName,
			GPUType:        it.Spec.GPUType,
			GPUCount:       gpus,
			CPUCores:       int64(it.Spec.CPU),
			Memory:         it.Spec.Memory,
			IsResourceSpec: it.Spec.IsResourceSpec,
		})
		if ref.Metric == metric {
			unitPrice = ref.UnitPrice
			currency = ref.Currency
		}
	}
	q, err := order.QuoteFor(it, metric, unitPrice, currency, nodeCount, durationDays)
	if err != nil {
		return order.Quote{}, nil, "", newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), "")
	}
	sellable, sellErr := s.Client.CountSellableNodes(ctx, cl, p, it.Name)
	if sellErr == nil {
		q.SellableNodes = sellable
	}
	resolvedOwner := ""
	if strings.EqualFold(payer, order.PayerMember) {
		resolvedOwner = firstNonEmpty(owner, p.Username)
	}
	if w, err := s.Store.EnsureWallet(ctx, ws, resolvedOwner, q.Currency); err == nil {
		q.WalletBalance = w.Balance
	}
	return q, cl, resolvedOwner, nil
}

func (s *Server) syncMarketPricing(ctx context.Context, currency string, refresh bool) (*pricingSyncOutput, error) {
	snap := s.Market.Fetch(ctx, currency, refresh)
	clusters, _ := s.selectClusters(ctx, "")
	seenFlavors := map[string]bool{}
	var synced []pricing.Rule
	for i := range clusters {
		cl := &clusters[i]
		its, err := s.Client.ListInstanceTypes(ctx, cl, authAdmin())
		if err != nil {
			continue
		}
		for _, it := range its {
			if seenFlavors[it.Name] {
				continue
			}
			seenFlavors[it.Name] = true
			var gpus int64
			if it.Spec.GPU != nil {
				gpus = int64(*it.Spec.GPU)
			}
			ref := pricing.ResolveReferencePrice(snap, &pricing.InstanceSpec{
				InstanceType:   it.Name,
				DisplayName:    it.Spec.DisplayName,
				GPUType:        it.Spec.GPUType,
				GPUCount:       gpus,
				CPUCores:       int64(it.Spec.CPU),
				Memory:         it.Spec.Memory,
				IsResourceSpec: it.Spec.IsResourceSpec,
			})
			if ref.UnitPrice == "" {
				continue
			}
			saved, err := s.Store.UpsertPricingRule(ctx, pricing.Rule{
				ID:           pricing.RuleID(ref.Metric, "", "", it.Name, ""),
				Metric:       ref.Metric,
				InstanceType: it.Name,
				UnitPrice:    ref.UnitPrice,
				Currency:     ref.Currency,
				Description:  ref.Description,
			})
			if err == nil {
				synced = append(synced, *saved)
			}
		}
	}
	out := &pricingSyncOutput{}
	out.Body.Source = "market"
	out.Body.Currency = snap.Currency
	out.Body.FXRate = snap.FXRate
	out.Body.FXSource = snap.FXSource
	out.Body.Channels = snap.Channels
	out.Body.Created = len(synced)
	out.Body.SyncedRules = synced
	out.Body.Items = synced
	out.Body.Total = len(synced)
	out.Body.Snapshot = snap
	return out, nil
}

func (s *Server) syncWorkspaceWalletSuspension(ctx context.Context, ws string, w *store.WalletRecord) {
	if w == nil {
		return
	}
	r, err := wallet.Parse(w.Balance)
	if err != nil {
		return
	}
	shouldSuspend := w.Suspended || r.Sign() <= 0
	reason := ""
	if shouldSuspend {
		reason = "wallet suspended or balance <= 0"
	}
	clusters, err := s.selectClusters(ctx, "")
	if err != nil {
		return
	}
	for _, cl := range clusters {
		_ = s.Store.UpsertWorkspaceSuspension(ctx, store.WorkspaceSuspension{
			Workspace: ws,
			Cluster:   cl.Name,
			Suspended: shouldSuspend,
			Reason:    reason,
			Synced:    false,
		})
	}
}

func inferMetricFromInstance(it *workspacev1alpha1.InstanceType) string {
	if it != nil && it.Spec.GPU != nil && *it.Spec.GPU > 0 {
		return "gpu-hour"
	}
	return "cpu-hour"
}

func parseOptionalTime(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("invalid RFC3339 time %q", raw)
	}
	u := t.UTC()
	return &u, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func randomEntryID(prefix string) string {
	_, h, err := auth.RandomToken(prefix)
	if err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + h[:16]
}

func authAdmin() *auth.Principal {
	return &auth.Principal{
		Username:      "system:kubeport-cloud",
		Role:          "platform_admin",
		Groups:        []string{auth.GroupPlatformAdmins},
		PlatformAdmin: true,
	}
}
