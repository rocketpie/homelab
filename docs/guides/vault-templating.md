# Vault Templating

Vault files (`vault.yml`) are [environment-specific](environment-switching.md),
encrypted, and not committed. The committed inventory files therefore carry
`# vault.yml:` template comments so the repository still describes the shape of
each vault.

## Goals

- **Recovery starter:** `Edit-Vault.ps1` seeds a missing vault from the sibling
  template comment. In a fresh environment, only secret values should need to
  be supplied from the password manager.
- **Readable vault-first diffs:** the local active vault is the source of truth.
  `build.ps1` regenerates template comments from vault contents with secret
  values redacted, so keys added or removed in a vault show up in the committed
  inventory diff.
- **No secret exposure:** template comments are committed plaintext. No secret
  value may appear in them.
- **No silent drift:** every new vault key must be reflected in the template
  comment. A template must not silently become stale.

## Redaction Model

`build.ps1` decrypts `vault.yml`, renders and overwrites the `# vault.yml:`
block at the bottom of the matching inventory file (usually `host.yml` or a
`group_vars` file). The `# vault.yml:` marker must stay at the bottom because
the sync replaces everything after it.

By default:

- every YAML scalar value becomes `SECRET_VALUE_HERE`;
- mapping keys, sequences, blank lines, indentation, and scalar styles such as
  quotes and `|` are preserved;
- block-scalar content becomes a single `SECRET_VALUE_HERE` line instead of
  preserving the inner text.

### Partial templates

To preserve part of a scalar or nested value, especially multi-line configuration text, 
add `# vault-redact: template` to that key line in the vault. 

eg.
```yml
secret_config: | # vault-redact: template
  [section]
  name = 'public'
  position = 32
  secret = 'actual-secret-value'
```

instead of being rendered into the `# vault.yml` block like this:
```yml
secret_config: |
  SECRET_VALUE_HERE
```

the vault.yml is now used to match the vault content, treating any `SECRET_VALUE_HERE`
as wildcards that matches any value at that position.

so the `# vault.yml` block can look like this:

```yml
secret_config: | # vault-redact: template
  [section]
  name = 'public'
  position = SECRET_VALUE_HERE
  secret = 'SECRET_VALUE_HERE'
```

A mismatch fails `build.ps1` instead of overwriting the template.

This keeps nested formats such as JSON without adding format-specific parsers. 
See [rclone-role.md](../playbooks/rclone-role.md) for a marked block example.

For a newly marked value with no template entry yet, the first sync emits a
default redacted placeholder. Edit the committed template comment to expose the
desired literals, then subsequent builds validate the vault against it.

## Rationale

### Why the vault is the source of truth

A committed template or schema that is authored separately from the vault can
fall out of sync when someone adds a key only to the vault. Generating the
comment from the vault makes every addition part of the same reviewable diff.

The `# vault-redact: template` marker switches only deliberate partial-redaction
values to validation mode. Unmarked values remain generated from the vault, so
ordinary additions are still visible without maintaining a second schema.

### Why all scalar values are redacted

Redacting everything avoids per-key rules for deciding what is "not really
secret". Even values such as an SMTP host, port, or address reveal
infrastructure and should stay hidden unless explicitly exposed. Keys remain
visible because they are the structure a recovery starter needs.

### Why unmarked block scalars are opaque

A multiline secret may be INI, JSON, a key, or arbitrary text. Preserving key
names while masking values requires knowing the format for certain. Guessing can
leak content that was not recognized as secret. Unmarked blocks therefore
collapse to one placeholder; partial redaction is an explicit declaration that
the surrounding structure is safe to commit.

### Why the marker lives on the vault key line

The marker lives with the value in the encrypted vault rather than in a separate
metadata file. It survives encryption and editor round-trips, is included when
`Edit-Vault.ps1` seeds a new vault, and cannot drift independently from the
value it governs. Literal text in a marked template is intentionally exposed;
keep a placeholder anywhere the value must stay secret.
