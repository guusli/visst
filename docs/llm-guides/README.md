# Development guides

Start with [repository guidance](../../AGENTS.md), then read the guide for the work
being changed. These guides hold the detailed conventions and procedures.

| Task | Guide |
| --- | --- |
| Understand the domain and write Rails code | [Architecture and conventions](architecture.md) |
| Set up an environment, run checks or prepare a PR | [Development and verification](development.md) |
| Change the JSON API | [Contract](../api/openapi.yml), checked by `test/controllers/api/v1_test.rb` |
| Write behavioral tests and fixtures | [Testing](testing.md) |
| Change design tokens or `DS::*` primitives | [Design system](design-system.md) |
| Change views, components, CSS, Stimulus or localization | [UI](ui.md) |
| Change provider imports, pending/FX metadata or diagnostics | [Provider sync guidance](providers.md) |
| Gate or release a preview feature | [Preview-feature gating](gating-a-preview-feature.md) |
