// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package messaging

import (
	"time"
)

// Option provides optional values for a revision.
type Option func(rev *Revision)

func SetHeader(key string, value any) Option {
	return func(rev *Revision) {
		rev.headers[key] = headerEntry{value: value}
	}
}

// SetHeaderParam sets a single parameter on a header, creating the entry if needed.
// Does not affect the header's value.
func SetHeaderParam(key, param, value string) Option {
	return func(rev *Revision) {
		e := rev.headers[key]
		if e.params == nil {
			e.params = make(map[string]string)
		}
		e.params[param] = value
		rev.headers[key] = e
	}
}

func SetContent(contentType string, value any) Option {
	return func(rev *Revision) {
		if rev.content == nil {
			rev.content = make(map[string]any)
		}
		rev.content[contentType] = value
	}
}

func Description(desc string) Option {
	return SetHeader(HeaderDescription, desc)
}

func Timestamp(timestamp time.Time) Option {
	return SetHeader(HeaderTimestamp, timestamp)
}

func Remove() Option {
	return SetHeader(HeaderRemove, true)
}

func Message(opts ...Option) *Revision {
	return NewRevision(append([]Option{SetHeader(HeaderElement, ElementMessage)}, opts...)...)
}

func Comment(opts ...Option) *Revision {
	return NewRevision(append([]Option{SetHeader(HeaderElement, ElementComment)}, opts...)...)
}

func Attachment(opts ...Option) *Revision {
	return NewRevision(append([]Option{SetHeader(HeaderElement, ElementAttachment)}, opts...)...)
}

func Link(opts ...Option) *Revision {
	return NewRevision(append([]Option{SetHeader(HeaderElement, ElementLink)}, opts...)...)
}

func Mention(opts ...Option) *Revision {
	return NewRevision(append([]Option{SetHeader(HeaderElement, ElementMention)}, opts...)...)
}

func Status(opts ...Option) *Revision {
	return NewRevision(append([]Option{SetHeader(HeaderElement, ElementStatus)}, opts...)...)
}

func Assignment(opts ...Option) *Revision {
	return NewRevision(append([]Option{SetHeader(HeaderElement, ElementAssignment)}, opts...)...)
}

func Tags(opts ...Option) *Revision {
	return NewRevision(append([]Option{SetHeader(HeaderElement, ElementTags)}, opts...)...)
}

func Field(name string, opts ...Option) *Revision {
	return NewRevision(append([]Option{
		SetHeader(HeaderElement, ElementField),
		SetHeaderParam(HeaderElement, "name", name),
	}, opts...)...)
}

func Metadata(name string, opts ...Option) *Revision {
	return NewRevision(append([]Option{
		SetHeader(HeaderElement, ElementMetadata),
		SetHeaderParam(HeaderElement, "name", name),
	}, opts...)...)
}
