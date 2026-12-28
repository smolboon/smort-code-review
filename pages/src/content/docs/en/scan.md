---
title: Code Scan
---

Use `smort review` for changes and `smort scan` for whole files, even without a diff. [Code Review](../review/)

## Start with one directory {#directory}

Replace `src` with a path relative to the repository root. Preview the file and line counts before sending full file contents to your configured model.

```bash
smort scan --path src --preview
```

If the selection looks right, connect a model and run the same command without `--preview`. [Model Configuration](../configuration/)

```bash
smort scan --path src
```

## Select files or directories {#paths}

```bash
smort scan --path src/api,src/checkout.ts
```

## Exclude generated files {#exclude}

```bash
smort scan --path src --exclude '**/generated/**,*.pb.go'
```

[Review Rules](../review-rules/)

## Scan the repository {#repository}

Without `--path`, Smort scans all eligible files. For large projects, preview first and scan in smaller batches to control token use.

For large runs, set `--max-tokens-budget` to limit total token use. The run can stop with partial results, so check coverage and warnings. [CLI Reference](../cli-reference/)

```bash
smort scan --preview
```

```bash
smort scan
```

## Resume interrupted work {#resume}

Find the session ID and repeat the original scope. Start a new run if the input has changed.

```bash
smort session list
smort scan --path src --resume <session-id>
```

[Session Viewer](../viewer/) · [CLI Reference](../cli-reference/)
