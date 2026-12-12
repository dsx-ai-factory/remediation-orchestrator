// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"net"
	"time"

	"golang.org/x/crypto/ssh"
)

func (sa *sshActivities) dialDirectSSH(ctx context.Context, address string, config *ssh.ClientConfig) (result *ssh.Client, err error) {
	start := time.Now()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if sa.metrics != nil {
		sa.metrics.RecordNativeDialDuration(ctx, recordNativeDialDurationArgs{
			DurationSeconds: time.Since(start).Seconds(), Success: err == nil, ErrorCategory: classifyConnectionError(err),
		})
	}
	if err != nil {
		return nil, err
	}
	// A canceled handshake must release the TCP connection even before SSH has a client.
	canceled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { conn.Close(); close(canceled) })
	defer func() {
		if !stop() {
			<-canceled
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			conn.Close()
			result = nil
		}
	}()
	ncc, chans, reqs, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		return nil, err
	}
	return ssh.NewClient(ncc, chans, reqs), nil
}
