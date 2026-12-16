// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The fitness wrapper: asks the shared result store for the decisions the
// planner named, through the screentest module that holds the store's
// configuration and HTTP profile
package touchless

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
)

// The sender a subject event names: the t3 ends with the pipeline's name.
const (
	fitnessSenderT4       = "NRO"
	fitnessSenderT3Prefix = "Screentest Touchless Pipeline "
)

type sharedStoreFitness struct {
	screentest screentestModule
}

var _ FitnessCapability = sharedStoreFitness{}

func newSharedStoreFitness(module screentestModule) sharedStoreFitness {
	return sharedStoreFitness{screentest: module}
}

func (f sharedStoreFitness) FitnessStoreConfigured(ctx workflow.Context) (bool, error) {
	return f.screentest.SharedResultStoreConfigured(ctx)
}

func (f sharedStoreFitness) DecideFitness(ctx workflow.Context, scope pipeline.ResolvedScope, phase pipeline.PhaseType, policy fitnessPolicyRef, subject fitnessSubject) (DomainFitness, error) {
	members := make([]sharedresultstore.FitnessSubject, 0, len(subject.Members))
	for _, member := range subject.Members {
		members = append(members, sharedresultstore.FitnessSubject{Target: member})
	}
	pair := scope.Scope()
	sender := sharedresultstore.EventSender{
		T4: fitnessSenderT4, T3: fitnessSenderT3Prefix + scope.RunSelectionTag(),
		ScriptName: pair.ScriptName, EntrypointName: pair.EntrypointName,
	}
	decision, err := f.screentest.DecideSharedResultStoreFitness(ctx, sender, string(phase)+" finished", policy.PolicyID, policy.PolicyVersion,
		sharedresultstore.FitnessSubject{Target: subject.Target, Members: members})
	if err != nil {
		return DomainFitness{}, err
	}
	return DomainFitness{RecordID: decision.RecordID, Verdict: decision.Verdict, MessageID: decision.MessageID}, nil
}
