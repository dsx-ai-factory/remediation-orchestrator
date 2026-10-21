# Internal Migration Plans

This directory tracks active Remediation Orchestrator migrations that are too operationally risky
to live only in an issue, chat, or merge request description.

Use it for phased changes that span deploys, workflow replay compatibility,
data or schema transitions, or multiple stacked merge requests. It is for
temporary coordination notes whose useful life is tied to the migration, rather
than ordinary implementation plans, release notes, user-facing docs, or durable
architecture decisions.

## Plan Lifecycle

Plans here are active working documents. A useful plan leaves enough breadcrumbs
for the next human or agent to understand what is blocked, what would make the
next phase actionable, how progress can be validated, and when the note can be
retired.

Keep the plan honest with the code: when a commit progresses the migration,
update the plan in the same commit so each repo snapshot describes the state it
contains.

When a migration is complete, the plan can be deleted or replaced with
durable documentation in the owning subsystem if the final behavior needs to be
taught long term. Git history can carry the temporary operational checklist.

## Sample Plan Outline

There is no required template. If a plan is likely to be revisited by other
people or periodic agents, one lightweight way to write it is:

```markdown
# Migration Name

Brief statement of what is being migrated and the target shape.

## [x] Phase One

What changed in this phase and what shape now exists.

## [ ] Next Phase

The next step, including any preconditions that must be met to proceed.

- [ ] No more active workflows with the pre-Phase One shape
- [x] A new API from a dependency is made available

## [ ] Third Phase
...

```

## Agent Notes

Agents may read these notes to help track progress, find blocked work, and judge
when it is safe to move to a next phase. Clear status, next actions, and
validation hints make that easier, but agents should work with whatever shape the
plan has.
