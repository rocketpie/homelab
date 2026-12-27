#!/usr/bin/env python3

import os
import re
import sys

import yaml

PLACEHOLDER = "SECRET_VALUE_HERE"
EXISTING_TEMPLATE_ENV = "HOMELAB_VAULT_TEMPLATE"
TEMPLATE_MARKER_RE = re.compile(r"#\s*vault-redact:\s*template\s*$")
MISSING = object()


class TemplateError(Exception):
    pass


def get_line_offsets(content):
    offsets = [0]
    total = 0
    for line in content.splitlines(keepends=True):
        total += len(line)
        offsets.append(total)
    if not content:
        return offsets
    if offsets[-1] != len(content):
        offsets.append(len(content))
    return offsets


def get_offset(offsets, line, column):
    return offsets[line] + column


def get_node_slice(content, offsets, node):
    start = get_offset(offsets, node.start_mark.line, node.start_mark.column)
    end = get_offset(offsets, node.end_mark.line, node.end_mark.column)
    return start, end, content[start:end]


def detect_newline(source):
    if "\r\n" in source:
        return "\r\n"
    if "\n" in source:
        return "\n"
    if "\r" in source:
        return "\r"
    return "\n"


def detect_block_indent(body_lines):
    indent_candidates = []
    for line in body_lines:
        stripped = line.rstrip("\r\n")
        if not stripped.strip():
            continue
        indent_candidates.append(re.match(r"^[ \t]*", line).group(0))

    if indent_candidates:
        return min(indent_candidates, key=len)

    return "  "


def render_placeholder(node_source, node_style):
    if node_style == "'":
        return "'" + PLACEHOLDER.replace("'", "''") + "'"

    if node_style in {"|", ">"}:
        source_lines = node_source.splitlines(keepends=True)
        header = source_lines[0].rstrip("\r\n") if source_lines else node_style
        newline = detect_newline(node_source)
        body_indent = detect_block_indent(source_lines[1:])
        trailing_newlines = ""
        trailing_match = re.search(r"((?:\r?\n)+)$", node_source)
        if trailing_match:
            trailing_newlines = trailing_match.group(1)
        return header + newline + body_indent + PLACEHOLDER + trailing_newlines

    return '"' + PLACEHOLDER + '"'


def line_has_template_marker(content, line_number):
    if line_number is None or line_number < 0:
        return False
    lines = content.splitlines()
    if line_number >= len(lines):
        return False
    return TEMPLATE_MARKER_RE.search(lines[line_number]) is not None


def get_line_indent(content, line_number):
    lines = content.splitlines()
    if line_number < 0 or line_number >= len(lines):
        return ""
    return re.match(r"^[ \t]*", lines[line_number]).group(0)


def reindent_multiline_source(source, delta):
    if delta == 0:
        return source

    lines = source.splitlines(keepends=True)
    for index in range(1, len(lines)):
        line = lines[index]
        if not line.strip():
            continue
        if delta > 0:
            lines[index] = " " * delta + line
        else:
            removable = min(-delta, len(line) - len(line.lstrip(" ")))
            lines[index] = line[removable:]
    return "".join(lines)


def ensure_block_template_marker(source):
    lines = source.splitlines(keepends=True)
    if not lines:
        return source

    first_line = lines[0]
    newline = ""
    if first_line.endswith("\r\n"):
        body = first_line[:-2]
        newline = "\r\n"
    elif first_line.endswith("\n"):
        body = first_line[:-1]
        newline = "\n"
    elif first_line.endswith("\r"):
        body = first_line[:-1]
        newline = "\r"
    else:
        body = first_line

    if TEMPLATE_MARKER_RE.search(body):
        return source

    lines[0] = body + " # vault-redact: template" + newline
    return "".join(lines)


def format_path(path):
    if not path:
        return "<root>"
    result = ""
    for part in path:
        if isinstance(part, int):
            result += f"[{part}]"
        elif result:
            result += f".{part}"
        else:
            result = str(part)
    return result


def load_yaml_data(content, label):
    try:
        return yaml.safe_load(content)
    except yaml.YAMLError as exc:
        problem = getattr(exc, "problem", None) or "invalid YAML"
        raise TemplateError(f"{label} is not valid YAML: {problem}")


def compose_yaml(content, label):
    try:
        return yaml.compose(content, Loader=yaml.SafeLoader)
    except yaml.YAMLError as exc:
        problem = getattr(exc, "problem", None) or "invalid YAML"
        raise TemplateError(f"{label} is not valid YAML: {problem}")


def index_template_nodes(node, path, nodes):
    if node is None:
        return
    nodes[path] = node

    if isinstance(node, yaml.MappingNode):
        for key_node, value_node in node.value:
            if isinstance(key_node, yaml.ScalarNode):
                index_template_nodes(value_node, path + (key_node.value,), nodes)
        return

    if isinstance(node, yaml.SequenceNode):
        for item_index, item_node in enumerate(node.value):
            index_template_nodes(item_node, path + (item_index,), nodes)


def lookup_data(data, path):
    current = data
    for part in path:
        if isinstance(current, dict):
            if part not in current:
                return MISSING
            current = current[part]
        elif isinstance(current, list):
            if not isinstance(part, int) or part < 0 or part >= len(current):
                return MISSING
            current = current[part]
        else:
            return MISSING
    return current


class TemplateContext:
    def __init__(self, content):
        self.content = content
        self.root = compose_yaml(content, "existing vault template comment")
        self.offsets = get_line_offsets(content)
        self.data = load_yaml_data(content, "existing vault template comment")
        self.nodes = {}
        index_template_nodes(self.root, (), self.nodes)


def template_matches(template_value, vault_value):
    if isinstance(template_value, str):
        if template_value == PLACEHOLDER:
            return not isinstance(vault_value, (dict, list))
        if PLACEHOLDER in template_value:
            if not isinstance(vault_value, str):
                return False
            parts = template_value.split(PLACEHOLDER)
            pattern = r"\A" + ".*?".join(re.escape(part) for part in parts) + r"\Z"
            return re.match(pattern, vault_value, re.DOTALL) is not None
        return type(template_value) is type(vault_value) and template_value == vault_value

    if isinstance(template_value, dict):
        if not isinstance(vault_value, dict):
            return False
        if set(template_value.keys()) != set(vault_value.keys()):
            return False
        return all(template_matches(template_value[key], vault_value[key]) for key in template_value)

    if isinstance(template_value, list):
        if not isinstance(vault_value, list) or len(template_value) != len(vault_value):
            return False
        return all(template_matches(item, actual) for item, actual in zip(template_value, vault_value))

    return type(template_value) is type(vault_value) and template_value == vault_value


def collect_generic_replacements(node, content, offsets, replacements, seen_spans):
    if isinstance(node, yaml.MappingNode):
        for _, value_node in node.value:
            collect_generic_replacements(value_node, content, offsets, replacements, seen_spans)
        return

    if isinstance(node, yaml.SequenceNode):
        for item_node in node.value:
            collect_generic_replacements(item_node, content, offsets, replacements, seen_spans)
        return

    if not isinstance(node, yaml.ScalarNode):
        return

    start, end, node_source = get_node_slice(content, offsets, node)
    span = (start, end)
    if span in seen_spans:
        return
    seen_spans.add(span)
    replacements.append((start, end, render_placeholder(node_source, node.style)))


def handle_template_value(
    node,
    path,
    content,
    offsets,
    vault_data,
    template_context,
    replacements,
    seen_spans,
):
    template_node = template_context.nodes.get(path) if template_context is not None else None
    if template_node is None:
        collect_generic_replacements(node, content, offsets, replacements, seen_spans)
        return

    template_value = lookup_data(template_context.data, path)
    vault_value = lookup_data(vault_data, path)
    if template_value is MISSING or vault_value is MISSING:
        raise TemplateError(
            f"Could not resolve vault template value for '{format_path(path)}'."
        )

    if not template_matches(template_value, vault_value):
        raise TemplateError(
            f"Vault value for '{format_path(path)}' does not match its "
            "'# vault-redact: template' comment. Update the template comment or vault value."
        )

    start, end, _ = get_node_slice(content, offsets, node)
    template_start, _, template_source = get_node_slice(
        template_context.content, template_context.offsets, template_node
    )
    if isinstance(template_node, yaml.ScalarNode) and template_node.style in {"|", ">"}:
        template_source = ensure_block_template_marker(template_source)

    vault_line_start = offsets[node.start_mark.line]
    vault_line_prefix = content[vault_line_start:start]
    template_line_start = template_context.offsets[template_node.start_mark.line]
    template_line_prefix = template_context.content[template_line_start:template_start]
    if vault_line_prefix.strip() == "" and template_line_prefix.strip() == "":
        # The value starts on its own line; preserve the template's indentation
        # instead of mixing the vault's first-line indent with template lines.
        start = vault_line_start
        template_source = template_line_prefix + template_source
    else:
        vault_indent = get_line_indent(content, node.start_mark.line)
        template_indent = get_line_indent(template_context.content, template_node.start_mark.line)
        template_source = reindent_multiline_source(
            template_source, len(vault_indent) - len(template_indent)
        )

    if (start, end) in seen_spans:
        return
    seen_spans.add((start, end))
    replacements.append((start, end, template_source))


def collect_replacements(
    node,
    path,
    content,
    offsets,
    vault_data,
    template_context,
    replacements,
    seen_spans,
):
    if isinstance(node, yaml.MappingNode):
        for key_node, value_node in node.value:
            key_name = key_node.value if isinstance(key_node, yaml.ScalarNode) else None
            child_path = path + (key_name,) if key_name is not None else path
            if isinstance(key_node, yaml.ScalarNode) and line_has_template_marker(
                content, key_node.start_mark.line
            ):
                handle_template_value(
                    value_node,
                    child_path,
                    content,
                    offsets,
                    vault_data,
                    template_context,
                    replacements,
                    seen_spans,
                )
            else:
                collect_replacements(
                    value_node,
                    child_path,
                    content,
                    offsets,
                    vault_data,
                    template_context,
                    replacements,
                    seen_spans,
                )
        return

    if isinstance(node, yaml.SequenceNode):
        for item_index, item_node in enumerate(node.value):
            child_path = path + (item_index,)
            if isinstance(item_node, yaml.ScalarNode) and line_has_template_marker(
                content, item_node.start_mark.line
            ):
                handle_template_value(
                    item_node,
                    child_path,
                    content,
                    offsets,
                    vault_data,
                    template_context,
                    replacements,
                    seen_spans,
                )
            else:
                collect_replacements(
                    item_node,
                    child_path,
                    content,
                    offsets,
                    vault_data,
                    template_context,
                    replacements,
                    seen_spans,
                )
        return

    if not isinstance(node, yaml.ScalarNode):
        return

    start, end, node_source = get_node_slice(content, offsets, node)
    span = (start, end)
    if span in seen_spans:
        return
    seen_spans.add(span)
    replacements.append((start, end, render_placeholder(node_source, node.style)))


def sanitize_yaml(content, template_context=None):
    if not content.strip():
        return ""

    root = compose_yaml(content, "vault")
    if root is None:
        return ""

    vault_data = load_yaml_data(content, "vault")
    offsets = get_line_offsets(content)
    replacements = []
    seen_spans = set()
    collect_replacements(
        root,
        (),
        content,
        offsets,
        vault_data,
        template_context,
        replacements,
        seen_spans,
    )

    # Replace only node spans so the source YAML layout stays intact.
    sanitized = content
    for start, end, replacement in sorted(replacements, reverse=True):
        sanitized = sanitized[:start] + replacement + sanitized[end:]

    return sanitized.rstrip("\r\n")


def main():
    content = sys.stdin.read()
    existing_template = os.environ.get(EXISTING_TEMPLATE_ENV)
    template_context = None
    if existing_template is not None and existing_template.strip():
        template_context = TemplateContext(existing_template)

    try:
        output = sanitize_yaml(content, template_context)
    except TemplateError as exc:
        print(f"render-vault-template.py: {exc}", file=sys.stderr)
        sys.exit(1)

    sys.stdout.write(output)


if __name__ == "__main__":
    main()
