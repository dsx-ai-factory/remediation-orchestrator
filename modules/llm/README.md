# LLM Module

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`llm*`: Documented setup.** LLM calls use an operator-selected compatible endpoint.
> Prerequisites: Supply an endpoint, model and credentials as documented; local compatible endpoints can be used.
>
> **`llm`: Documented setup.** LLM calls use an operator-selected compatible endpoint.
> Prerequisites: Supply an endpoint, model and credentials as documented; local compatible endpoints can be used.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

The LLM module sends requests to a configured `/chat/completions` API and exposes them to workflows through `llm.chat`. The provider can be any service that implements the request and response contract expected by the module.

## Network and data disclosure

Enabling this module makes outbound HTTPS requests to `base_url`. Each request carries the prompt content and the configured API key to that endpoint. Configure only an endpoint you trust and ensure the prompts comply with your data-handling requirements.

Remediation Orchestrator does not choose an endpoint or model implicitly. Both `base_url` and `api_key` are required, and either `default_model` or at least one capability ladder must be configured.

## Configuration

```toml
[modules.llm]
base_url = "https://api.openai.com/v1/"
api_key = "{env:LLM_API_KEY}"
default_capability = "standard"
# reasoning_effort = "medium"

[modules.llm.capabilities]
standard = ["gpt-4.1", "gpt-4o"]
high_reasoning = ["o3", "o4-mini"]
fast_cheap = ["gpt-4.1-mini", "gpt-4o-mini"]
```

The module appends `/chat/completions` to `base_url`. An explicit model passed to `llm.chat` is tried first, followed by the configured capability ladder. The `high_reasoning` capability sets `reasoning_effort` to `high`; other capabilities use the configured value.
