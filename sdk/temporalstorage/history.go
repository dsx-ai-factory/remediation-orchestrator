// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalstorage

import (
	"context"
	"fmt"
	"slices"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/proxy"
	sdkpb "go.temporal.io/api/sdk/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/encoding/protojson"
)

// ReferenceMessageType identifies the SDK's preview external-storage reference format.
const ReferenceMessageType = "temporal.api.sdk.v1.ExternalStorageReference"

const (
	historyHydrationTimeout   = 10 * time.Minute
	historyHydrationBatchSize = 8
)

type historyStorageKey struct{}

// WithHistoryStorage supplies deployment storage to HTTP requests, activities,
// and CLI history readers. It does not change the caller's cancellation or deadline.
func WithHistoryStorage(ctx context.Context, storage *converter.ExternalStorage) context.Context {
	return context.WithValue(ctx, historyStorageKey{}, storage)
}

// GetWorkflowHistory resolves each event only when Next is called, after the SDK
// returns it. The SDK owns pagination and RawHistory decoding; storage reads use
// the caller's context rather than the SDK's shorter RPC context.
func GetWorkflowHistory(ctx context.Context, c client.Client, workflowID, runID string, isLongPoll bool, filter enumspb.HistoryEventFilterType) client.HistoryEventIterator {
	return &historyIterator{ctx: ctx, iterator: c.GetWorkflowHistory(ctx, workflowID, runID, isLongPoll, filter)}
}

type historyIterator struct {
	ctx      context.Context
	iterator client.HistoryEventIterator
	err      error
}

func (i *historyIterator) HasNext() bool {
	return i.err == nil && i.iterator.HasNext()
}

func (i *historyIterator) Next() (*historypb.HistoryEvent, error) {
	if i.err != nil {
		return nil, i.err
	}
	if err := i.ctx.Err(); err != nil {
		i.err = err
		return nil, err
	}
	event, err := i.iterator.Next()
	if err == nil {
		err = ResolveHistory(i.ctx, &historypb.History{Events: []*historypb.HistoryEvent{event}}, nil)
	}
	if err != nil {
		i.err = err
		return nil, err
	}
	return event, nil
}

// ResolveHistory resolves native SDK references before Maestro inspects history
// payloads itself. The SDK resolves worker tasks, but leaves GetWorkflowHistory
// results untouched. This adapter is pinned to the SDK's preview reference format.
// The history is mutated only after all downloads succeed. If storage is nil,
// use the deployment storage attached by WithHistoryStorage.
func ResolveHistory(ctx context.Context, h *historypb.History, storage *converter.ExternalStorage) error {
	if h == nil {
		return nil
	}
	if storage == nil {
		storage, _ = ctx.Value(historyStorageKey{}).(*converter.ExternalStorage)
	}
	drivers := make(map[string]converter.StorageDriver)
	if storage != nil {
		for _, d := range storage.Drivers {
			drivers[d.Name()] = d
		}
	}

	// Walk before fetching so concurrent downloads never mutate the protobuf
	// tree while it is being visited. Commit replacements only after all succeed.
	type reference struct {
		key   string
		claim converter.StorageDriverClaim
	}
	references := make(map[string][]reference)
	seen := make(map[string]bool)
	err := proxy.VisitPayloads(ctx, h, proxy.VisitPayloadsOptions{
		SkipSearchAttributes: true,
		Visitor: func(_ *proxy.VisitPayloadsContext, payloads []*commonpb.Payload) ([]*commonpb.Payload, error) {
			for _, p := range payloads {
				if string(p.GetMetadata()[converter.MetadataEncoding]) != converter.MetadataEncodingProtoJSON || string(p.GetMetadata()[converter.MetadataMessageType]) != ReferenceMessageType {
					continue
				}
				key := string(p.Data)
				// The metadata check above identifies this key as a serialized external-storage reference.
				// The seen lookup hashes only this small reference, keeping the check cheap.
				if seen[key] {
					continue
				}
				seen[key] = true
				ref := &sdkpb.ExternalStorageReference{}
				if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(p.Data, ref); err != nil {
					return nil, fmt.Errorf("decode external history reference: %w", err)
				}
				if _, ok := drivers[ref.DriverName]; !ok {
					return nil, fmt.Errorf("external history references unavailable driver %q", ref.DriverName)
				}
				references[ref.DriverName] = append(references[ref.DriverName], reference{key: key, claim: converter.StorageDriverClaim{ClaimData: ref.ClaimData}})
			}
			return payloads, nil
		},
	})
	if err != nil || len(references) == 0 {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, historyHydrationTimeout)
	defer cancel()
	byReference := make(map[string]*commonpb.Payload, len(seen))
	// The native S3 driver retrieves a batch concurrently and cancels sibling
	// reads on failure. Bound batch size instead of scheduling downloads here.
	for driverName, refs := range references {
		for batch := range slices.Chunk(refs, historyHydrationBatchSize) {
			if err := ctx.Err(); err != nil {
				return err
			}
			claims := make([]converter.StorageDriverClaim, len(batch))
			for i, ref := range batch {
				claims[i] = ref.claim
			}
			payloads, err := drivers[driverName].Retrieve(converter.StorageDriverRetrieveContext{Context: ctx}, claims)
			if err != nil {
				return fmt.Errorf("retrieve external history payload: %w", err)
			}
			if len(payloads) != len(batch) {
				return fmt.Errorf("external history driver returned %d payloads for %d claims", len(payloads), len(batch))
			}
			for i, ref := range batch {
				if payloads[i] == nil {
					return fmt.Errorf("external history driver returned nil payload")
				}
				byReference[ref.key] = payloads[i]
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return proxy.VisitPayloads(ctx, h, proxy.VisitPayloadsOptions{
		SkipSearchAttributes: true,
		Visitor: func(_ *proxy.VisitPayloadsContext, payloads []*commonpb.Payload) ([]*commonpb.Payload, error) {
			for i, p := range payloads {
				if string(p.GetMetadata()[converter.MetadataEncoding]) == converter.MetadataEncodingProtoJSON && string(p.GetMetadata()[converter.MetadataMessageType]) == ReferenceMessageType {
					payloads[i] = byReference[string(p.Data)]
				}
			}
			return payloads, nil
		},
	})
}
