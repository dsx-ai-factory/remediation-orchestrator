// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"testing"
	"testing/synctest"
)

type blockingJSONMarshaler struct {
	started chan struct{}
	release chan struct{}
}

func (m blockingJSONMarshaler) MarshalJSON() ([]byte, error) {
	close(m.started)
	<-m.release
	return []byte(`{}`), nil
}

func TestActivityMetricsSerializesDataSynchronously(t *testing.T) {
	interceptor, err := NewActivityMetricsInterceptor()
	if err != nil {
		t.Fatalf("failed to create activity metrics interceptor: %v", err)
	}

	tests := []struct {
		name   string
		record func(interface{}, string)
	}{
		{name: "arguments", record: interceptor.recordArgsSize},
		{name: "result", record: interceptor.recordResultSize},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := make(chan struct{})
				release := make(chan struct{})
				returned := make(chan struct{})

				go func() {
					test.record(blockingJSONMarshaler{started: started, release: release}, "test-activity")
					close(returned)
				}()

				<-started
				synctest.Wait()
				select {
				case <-returned:
					t.Fatal("size recording returned before JSON serialization completed")
				default:
				}

				close(release)
				synctest.Wait()
				select {
				case <-returned:
				default:
					t.Fatal("size recording did not return after JSON serialization completed")
				}
			})
		})
	}
}
