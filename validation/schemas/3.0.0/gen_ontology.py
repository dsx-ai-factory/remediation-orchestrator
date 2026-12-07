#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Generate an ontology for each contract in 3.0.0 from its schema files.

The directory holds four roots -- the test decision record, the dispatch
message, the fitness policy and the fitness decision record -- sharing one
definitions/ directory. Each gets its own diagram, built from the definitions
that root can actually reach, so no diagram shows another contract's types as
orphans.

Containment edges are read from the schema: a $ref to a definition file, or an
object defined inline. Inline objects get a class of their own, marked
<<inline>>, because flattening them to a bare "object" hides real structure --
metric.stats and metric.evidence are defined inline and carry eight statistics
and three mutually exclusive evidence forms between them.

The by-name and by-id reference edges cannot be read from the schema, because
JSON Schema has no way to express them. They are listed explicitly below and are
exactly the relationships that ingestion has to check by hand.

Writes two files per contract and nothing to stdout:

  ontology_results.mmd          the diagram as raw mermaid, no fences
  ontology_results.excalidraw   the same diagram as an editable Excalidraw scene
  ontology_dispatch.mmd         the same pair, for the dispatch message
  ontology_dispatch.excalidraw
  ontology_policy.mmd           the same pair, for the fitness policy
  ontology_policy.excalidraw
  ontology_fitness.mmd          the same pair, for the fitness decision record
  ontology_fitness.excalidraw

Both come from one graph model built from the schema, so they cannot drift
apart. Nothing here needs pasting by hand.

Only the .mmd files are committed. The .excalidraw scenes are gitignored: they
are large generated JSON that reviews as noise, and anyone who wants an editable
diagram runs this script to get one.

Run from the repo root:  python3 validation/schemas/3.0.0/gen_ontology.py
"""

import json
import os
import re
import sys
from collections import Counter

BASE = os.path.dirname(os.path.abspath(__file__))
DEFS = os.path.join(BASE, "definitions")

# Excalidraw rendering constants. Cascadia (fontFamily 3) is monospace, so a
# character advance of 0.6em estimates text width closely enough to size boxes.
FONT_SIZE = 16
CHAR_W = FONT_SIZE * 0.6
LINE_H = FONT_SIZE * 1.25
PAD_X, PAD_Y = 14, 12
GAP_X, GAP_Y = 60, 110

ROOT_STYLE = {"strokeColor": "#1971c2", "backgroundColor": "#e7f5ff", "strokeWidth": 2, "strokeStyle": "solid"}
DEF_STYLE = {"strokeColor": "#1e1e1e", "backgroundColor": "#ffffff", "strokeWidth": 2, "strokeStyle": "solid"}
INLINE_STYLE = {"strokeColor": "#868e96", "backgroundColor": "#f1f3f5", "strokeWidth": 1, "strokeStyle": "dashed"}
CONTAIN_STYLE = {"strokeColor": "#1e1e1e", "strokeStyle": "solid"}
REFER_STYLE = {"strokeColor": "#1971c2", "strokeStyle": "dashed"}

# The four contracts in this directory. Each names its root schema, the class
# that root becomes in the diagram, the by-id relationships JSON Schema cannot
# express as (from, to, label), and where its three artifacts are written.
CONTRACTS = [
    {
        "root_file": "screen_test_results_schema.json",
        "root_class": "TestDecisionRecord",
        "id_refs": [
            ("result", "artifact", "artifact_ids"),
            ("metric", "artifact", "evidence.artifact_ids"),
            ("TestDecisionRecord", "TestDecisionRecord", "retry_record_ids"),
        ],
        "mmd": "ontology_results.mmd",
        "exc": "ontology_results.excalidraw",
    },
    {
        "root_file": "dispatch_message_schema.json",
        "root_class": "DispatchMessage",
        # A cancel names invocations minted by an earlier TEST_INVOCATION. The
        # criterion's metric_name names a metric that only exists on the way back,
        # so it has no class here to point at and is left to the prose.
        "id_refs": [
            ("test_cancel_body", "invocation", "invocation_ids"),
        ],
        "mmd": "ontology_dispatch.mmd",
        "exc": "ontology_dispatch.excalidraw",
    },
    {
        "root_file": "fitness_policy_schema.json",
        "root_class": "FitnessPolicy",
        # A requirement's test names results that exist only in records, and a
        # criterion's metric_name a metric that exists only on the way back, so
        # those have no class to point at.
        "id_refs": [],
        "mmd": "ontology_policy.mmd",
        "exc": "ontology_policy.excalidraw",
    },
    {
        "root_file": "fitness_decision_record_schema.json",
        "root_class": "FitnessDecisionRecord",
        # A result evidence entry names a test decision record, which belongs to
        # another contract and has no class here.
        "id_refs": [],
        "mmd": "ontology_fitness.mmd",
        "exc": "ontology_fitness.excalidraw",
    },
]

# id(schema_dict) -> mermaid class name, for objects defined inline.
INLINE = {}


def ref_name(ref):
    return re.sub(r"\.json$", "", ref.rsplit("/", 1)[-1])


def through_allof(prop):
    """A property written as allOf is one type with a constraint bolted on.

    The dispatch contains a criterion as allOf[$ref criterion, not resolved_from].
    Read past the constraint to the branch carrying the identity, or the class
    is drawn as an anonymous object and the containment edge is lost.
    """
    if not isinstance(prop, dict) or "allOf" not in prop:
        return prop
    merged = {k: v for k, v in prop.items() if k != "allOf"}
    for branch in prop["allOf"]:
        if not isinstance(branch, dict):
            continue
        for k in ("$ref", "type", "properties", "items", "enum"):
            if k in branch and k not in merged:
                merged[k] = branch[k]
    return merged


def inline_target(prop):
    """The inline object a property contains, with its cardinality."""
    if not isinstance(prop, dict):
        return None, None
    if prop.get("type") == "object" and "properties" in prop:
        return prop, "1"
    if prop.get("type") == "array":
        items = prop.get("items")
        if isinstance(items, dict) and "properties" in items:
            return items, "*"
    return None, None


def collect_inline(parent, schema, found):
    """Walk properties depth-first, recording every inline object."""
    for prop, spec in schema.get("properties", {}).items():
        target, card = inline_target(spec)
        if target is None:
            continue
        found.append((parent, prop, target))
        collect_inline(prop, target, found)


def register_inline(root_class, root, defs):
    """Name every inline object. Bare property name unless it collides."""
    found = []
    collect_inline(root_class, root, found)
    for name in sorted(defs):
        collect_inline(name, defs[name], found)
    counts = Counter(prop for _, prop, _ in found)
    ordered = []
    for parent, prop, target in found:
        name = prop
        if counts[prop] > 1:
            prefix = re.sub(r"(?<=[a-z0-9])(?=[A-Z])", "_", parent).lower()
            name = f"{prefix}_{prop}"
        INLINE[id(target)] = name
        ordered.append((name, target))
    return ordered


def type_of(prop):
    prop = through_allof(prop)
    if "$ref" in prop:
        return ref_name(prop["$ref"])
    target, card = inline_target(prop)
    if target is not None and id(target) in INLINE:
        return INLINE[id(target)] + ("[]" if card == "*" else "")
    t = prop.get("type")
    if isinstance(t, list):
        # "/" not "|": a pipe breaks mermaid's class-member parsing.
        return "/".join(t)
    if t == "array":
        items = through_allof(prop.get("items", {}))
        if "$ref" in items:
            return ref_name(items["$ref"]) + "[]"
        return items.get("type", "any") + "[]"
    ap = prop.get("additionalProperties")
    if t == "object" and isinstance(ap, dict):
        inner = ref_name(ap["$ref"]) if "$ref" in ap else ap.get("type", "any")
        return "map~" + inner + "~"
    if prop.get("enum"):
        return "enum"
    if prop.get("format") == "date-time":
        return "datetime"
    return t or "any"


def refs_in(prop):
    """Contained classes a property points at, with cardinality."""
    prop = through_allof(prop)
    if "$ref" in prop:
        return [(ref_name(prop["$ref"]), "1")]
    target, card = inline_target(prop)
    if target is not None and id(target) in INLINE:
        return [(INLINE[id(target)], card)]
    if prop.get("type") == "array":
        items = through_allof(prop.get("items", {}))
        if "$ref" in items:
            return [(ref_name(items["$ref"]), "*")]
    ap = prop.get("additionalProperties")
    if isinstance(ap, dict) and "$ref" in ap:
        return [(ref_name(ap["$ref"]), "*")]
    return []


def all_refs(node):
    """Every $ref name anywhere in a schema, including inside allOf/if/then/not."""
    if isinstance(node, dict):
        for k, v in node.items():
            if k == "$ref" and isinstance(v, str):
                yield ref_name(v)
            else:
                yield from all_refs(v)
    elif isinstance(node, list):
        for v in node:
            yield from all_refs(v)


def uses(node, found, counted=False):
    """Every place a schema uses a shared type, with the fields that place excludes or demands.

    definitions/ is shared, so a type carries the union of what every contract
    needs and each use site subtracts what does not apply to it, written as
    allOf[$ref type, not required field]. A bare $ref excludes nothing. The
    criterion is the case in 3.0.0: a dispatch and a policy exclude
    resolved_from, which only a record stamps, and metric, which does not exist
    until one comes back. A use site can also demand a field the type leaves
    optional, written as allOf[$ref type, required field]. The framework is the
    case in 3.0.0: a record demands version, and a dispatch excludes it.

    found maps each type to one (excluded, demanded) pair of field sets per
    use. A field leaves a diagram only when every use of its type in that
    contract excludes it: the fitness decision reads criterion through a
    requirement, which excludes metric, and through an evaluation, which
    requires it, so it keeps metric. Likewise a field is drawn as required only
    when every use demands it. counted marks the allOf branch whose $ref has
    already been recorded, so it is not recorded a second time as a bare use.
    """
    if isinstance(node, dict):
        ref = node.get("$ref")
        if isinstance(ref, str) and not counted:
            found.setdefault(ref_name(ref), []).append((set(), set()))
        branches = node.get("allOf") if isinstance(node.get("allOf"), list) else []
        ref_branch = next((b for b in branches if isinstance(b, dict) and "$ref" in b), None)
        if ref_branch is not None:
            excluded = {
                field
                for b in branches
                if isinstance(b, dict) and isinstance(b.get("not"), dict)
                for field in b["not"].get("required", [])
            }
            demanded = {
                field
                for b in branches
                if isinstance(b, dict) and b is not ref_branch
                for field in b.get("required", [])
            }
            found.setdefault(ref_name(ref_branch["$ref"]), []).append((excluded, demanded))
        for k, v in node.items():
            if k == "allOf" and v is branches:
                for b in branches:
                    uses(b, found, counted=b is ref_branch)
            elif k != "$ref":
                uses(v, found)
    elif isinstance(node, list):
        for v in node:
            uses(v, found)
    return found


def subtract(schema, field):
    """Drop a field from a schema, and any rule that named it."""
    schema.get("properties", {}).pop(field, None)
    if field in schema.get("required", []):
        schema["required"] = [f for f in schema["required"] if f != field]
    for rule in ("oneOf", "anyOf"):
        if rule in schema:
            schema[rule] = [b for b in schema[rule] if field not in b.get("required", [])]
            # A choice with one branch left is no longer a choice: what that
            # branch asked for is now simply required, and the diagram should
            # mark it so. criterion's metric_name is the case in 3.0.0.
            if len(schema[rule]) == 1:
                required = schema.setdefault("required", [])
                for f in schema[rule][0].get("required", []):
                    if f not in required:
                        required.append(f)
            if len(schema[rule]) < 2:
                del schema[rule]
    return schema


def demand(schema, field):
    """Mark a field required, as every use of the schema in this contract does."""
    required = schema.setdefault("required", [])
    if field in schema.get("properties", {}) and field not in required:
        required.append(field)
    return schema


def reachable(root, on_disk):
    """Only what this root can actually reach, since definitions/ is shared."""
    defs, queue = {}, list(all_refs(root))
    while queue:
        name = queue.pop()
        if name in defs or name not in on_disk:
            continue
        defs[name] = on_disk[name]
        queue.extend(all_refs(defs[name]))
    return defs


def load(root_file):
    root = json.load(open(os.path.join(BASE, root_file)))
    on_disk = {}
    for f in sorted(os.listdir(DEFS)):
        if f.endswith(".json"):
            on_disk[re.sub(r"\.json$", "", f)] = json.load(open(os.path.join(DEFS, f)))

    defs = reachable(root, on_disk)
    found = uses(root, {})
    for schema in defs.values():
        uses(schema, found)
    for owner, sites in found.items():
        if owner in defs:
            for field in sorted(set.intersection(*(excluded for excluded, _ in sites))):
                subtract(defs[owner], field)
            for field in sorted(set.intersection(*(demanded for _, demanded in sites))):
                demand(defs[owner], field)
    # Subtracting can strand a type the excluded field was the only route to, so
    # walk again rather than keeping a class nothing points at.
    defs = reachable(root, {**on_disk, **defs})
    # A definition with no fields, such as the verdict rules, constrains its user
    # rather than holding data, so it has no class to draw.
    defs = {name: schema for name, schema in defs.items() if schema.get("properties")}
    return root, dict(sorted(defs.items()))


def members_of(schema):
    """[(mark, type, name)] for one class, in document order."""
    req = set(schema.get("required", []))
    out = []
    for prop, spec in schema.get("properties", {}).items():
        out.append(("+" if prop in req else "-", type_of(spec), prop))
    return out


def edges_for(owner, schema):
    out = []
    for prop, spec in schema.get("properties", {}).items():
        for target, card in refs_in(spec):
            out.append((owner, target, prop, card))
    return out


def build_model(contract):
    """The graph, built once from the schema and rendered to every format."""
    root_class = contract["root_class"]
    root, defs = load(contract["root_file"])
    # id() is only unique among live objects, and the previous contract's
    # schemas are gone by now, so a stale entry could alias a fresh dict.
    INLINE.clear()
    inline_classes = register_inline(root_class, root, defs)

    classes = [{"name": root_class, "kind": "root", "members": members_of(root)}]
    for name in sorted(defs):
        classes.append({"name": name, "kind": "def", "members": members_of(defs[name])})
    for name, schema in inline_classes:
        classes.append({"name": name, "kind": "inline", "members": members_of(schema)})

    contain = edges_for(root_class, root)
    for name in sorted(defs):
        contain += edges_for(name, defs[name])
    for name, schema in inline_classes:
        contain += edges_for(name, schema)

    # Mermaid draws every edge between one pair of classes in the same place, so
    # two edges with different labels overlap and one label becomes unreadable.
    # This bites hardest on self-references, where both loops anchor identically.
    # Collapse them into one edge carrying both field names, for containment and
    # reference edges alike. A collapsed containment edge is many if any of its
    # fields is.
    held = {}
    for src, dst, label, card in contain:
        labels, cards = held.setdefault((src, dst), ([], set()))
        if label not in labels:
            labels.append(label)
        cards.add(card)
    contain = sorted(
        (src, dst, ", ".join(labels), "*" if "*" in cards else "1") for (src, dst), (labels, cards) in held.items()
    )

    grouped = {}
    for src, dst, label in contract["id_refs"]:
        grouped.setdefault((src, dst), []).append(label)
    refer = [(src, dst, ", ".join(ls)) for (src, dst), ls in grouped.items()]

    return {"root": root_class, "classes": classes, "contain": contain, "refer": refer}


# --------------------------------------------------------------- mermaid


def render_mermaid(model):
    out = ["classDiagram", "    direction TB", ""]
    for c in model["classes"]:
        out.append(f"    class {c['name']} {{")
        if c["kind"] == "inline":
            out.append("        <<inline>>")
        for mark, typ, name in c["members"]:
            out.append(f"        {mark}{typ} {name}")
        out.append("    }")
        out.append("")
    for src, dst, label, card in model["contain"]:
        out.append(f'    {src} "1" *-- "{card}" {dst} : {label}')
    out.append("")
    for src, dst, label in model["refer"]:
        out.append(f"    {src} ..> {dst} : {label}")
    return "\n".join(out)


# ------------------------------------------------------------ excalidraw


def _el(seq, kind, **kw):
    """One Excalidraw element with the fields every element must carry.

    Seeds and nonces are derived from the sequence number rather than randomised,
    so regenerating an unchanged schema produces an identical file.
    """
    base = {
        "id": kw.pop("id"),
        "type": kind,
        "angle": 0,
        "strokeColor": "#1e1e1e",
        "backgroundColor": "transparent",
        "fillStyle": "solid",
        "strokeWidth": 2,
        "strokeStyle": "solid",
        "roughness": 0,
        "opacity": 100,
        "groupIds": [],
        "frameId": None,
        "index": f"a{seq:04d}",
        "roundness": None,
        "seed": 100000 + seq,
        "version": 1,
        "versionNonce": 200000 + seq,
        "isDeleted": False,
        "boundElements": [],
        "updated": 1,
        "link": None,
        "locked": False,
    }
    base.update(kw)
    return base


def _box_text(cls):
    lines = [cls["name"]]
    if cls["kind"] == "inline":
        lines.append("«inline»")
    lines.append("")
    for mark, typ, name in cls["members"]:
        lines.append(f"{mark} {name}: {typ}")
    return lines


def _layers(model):
    """Assign each class a depth by walking containment from the root."""
    children = {}
    for src, dst, _, _ in model["contain"]:
        children.setdefault(src, []).append(dst)
    depth = {model["root"]: 0}
    frontier = [model["root"]]
    while frontier:
        nxt = []
        for node in frontier:
            for kid in children.get(node, []):
                if kid not in depth:  # self-edges and revisits ignored
                    depth[kid] = depth[node] + 1
                    nxt.append(kid)
        frontier = nxt
    for c in model["classes"]:  # anything unreached sits last
        depth.setdefault(c["name"], max(depth.values()) + 1)
    return depth


def _layout(model):
    """Size every box from its text, then place layers top to bottom."""
    boxes = {}
    for cls in model["classes"]:
        lines = _box_text(cls)
        w = max(len(ln) for ln in lines) * CHAR_W + 2 * PAD_X
        h = len(lines) * LINE_H + 2 * PAD_Y
        boxes[cls["name"]] = {"cls": cls, "lines": lines, "w": w, "h": h}

    depth = _layers(model)
    rows = {}
    for name, b in boxes.items():
        rows.setdefault(depth[name], []).append(name)

    y = 0.0
    for d in sorted(rows):
        row = sorted(rows[d], key=lambda n: boxes[n]["w"], reverse=True)
        total = sum(boxes[n]["w"] for n in row) + GAP_X * (len(row) - 1)
        x = -total / 2
        for name in row:
            boxes[name]["x"] = x
            boxes[name]["y"] = y
            x += boxes[name]["w"] + GAP_X
        y += max(boxes[n]["h"] for n in row) + GAP_Y
    return boxes


def _anchor(src, dst):
    """Where an arrow leaves one box and meets another, edge to edge."""
    sx, sy = src["x"] + src["w"] / 2, src["y"] + src["h"] / 2
    dx, dy = dst["x"] + dst["w"] / 2, dst["y"] + dst["h"] / 2
    if dst["y"] >= src["y"] + src["h"]:  # target below
        return (sx, src["y"] + src["h"]), (dx, dst["y"])
    if src["y"] >= dst["y"] + dst["h"]:  # target above
        return (sx, src["y"]), (dx, dst["y"] + dst["h"])
    if dx >= sx:  # same band, to the right
        return (src["x"] + src["w"], sy), (dst["x"], dy)
    return (src["x"], sy), (dst["x"] + dst["w"], dy)


def render_excalidraw(model):
    boxes = _layout(model)
    elements, seq = [], 0

    def nxt():
        nonlocal seq
        seq += 1
        return seq

    style = {"root": ROOT_STYLE, "def": DEF_STYLE, "inline": INLINE_STYLE}
    for name in sorted(boxes):
        b = boxes[name]
        gid = f"g-{name}"
        rid, tid = f"r-{name}", f"t-{name}"
        text = "\n".join(b["lines"])
        elements.append(
            _el(
                nxt(),
                "rectangle",
                id=rid,
                x=b["x"],
                y=b["y"],
                width=b["w"],
                height=b["h"],
                groupIds=[gid],
                roundness={"type": 3},
                **style[b["cls"]["kind"]],
            )
        )
        elements.append(
            _el(
                nxt(),
                "text",
                id=tid,
                x=b["x"] + PAD_X,
                y=b["y"] + PAD_Y,
                width=b["w"] - 2 * PAD_X,
                height=len(b["lines"]) * LINE_H,
                groupIds=[gid],
                strokeColor="#1e1e1e",
                text=text,
                originalText=text,
                fontSize=FONT_SIZE,
                fontFamily=3,
                textAlign="left",
                verticalAlign="top",
                containerId=None,
                autoResize=True,
                lineHeight=1.25,
            )
        )

    by_id = {e["id"]: e for e in elements}

    def arrow(src, dst, label, sty):
        """One edge, with two-way bindings so the scene stays editable.

        Excalidraw records a binding on both sides: the arrow names the shapes,
        and each shape lists the arrow in boundElements. Writing only one side
        leaves arrows that do not follow a shape when it is dragged. The label
        binds to the arrow the same way, so it travels with it.
        """
        aid = f"a-{src}-{dst}-{label}".replace(" ", "").replace(",", "-")
        sb, db = boxes[src], boxes[dst]
        self_edge = src == dst
        if self_edge:  # out the right side and back
            x0, y0 = sb["x"] + sb["w"], sb["y"] + sb["h"] / 3
            pts = [[0, 0], [70, 0], [70, sb["h"] / 3], [0, sb["h"] / 3]]
        else:
            (x0, y0), (x1, y1) = _anchor(sb, db)
            pts = [[0, 0], [x1 - x0, y1 - y0]]
        lid = f"l-{aid}"
        elements.append(
            _el(
                nxt(),
                "arrow",
                id=aid,
                x=x0,
                y=y0,
                width=max(abs(p[0]) for p in pts),
                height=max(abs(p[1]) for p in pts),
                points=pts,
                lastCommittedPoint=None,
                startBinding=None if self_edge else {"elementId": f"r-{src}", "focus": 0, "gap": 4},
                endBinding=None if self_edge else {"elementId": f"r-{dst}", "focus": 0, "gap": 4},
                startArrowhead=None,
                endArrowhead="triangle",
                elbowed=False,
                boundElements=[{"id": lid, "type": "text"}],
                **sty,
            )
        )
        ends = [f"r-{src}"] if self_edge else [f"r-{src}", f"r-{dst}"]
        for shape in ends:
            by_id[shape]["boundElements"].append({"id": aid, "type": "arrow"})
        elements.append(
            _el(
                nxt(),
                "text",
                id=lid,
                x=x0 + pts[-1][0] / 2 - len(label) * CHAR_W * 0.35,
                y=y0 + pts[-1][1] / 2 - LINE_H / 2,
                width=len(label) * CHAR_W * 0.7,
                height=LINE_H,
                text=label,
                originalText=label,
                strokeColor=sty["strokeColor"],
                fontSize=12,
                fontFamily=3,
                textAlign="center",
                verticalAlign="middle",
                containerId=aid,
                lineHeight=1.25,
            )
        )

    for src, dst, label, card in model["contain"]:
        arrow(src, dst, f"{label} [{card}]", CONTAIN_STYLE)
    for src, dst, label in model["refer"]:
        arrow(src, dst, label, REFER_STYLE)

    return {
        "type": "excalidraw",
        "version": 2,
        "source": "validation/schemas/3.0.0/gen_ontology.py",
        "elements": elements,
        "appState": {"gridSize": None, "viewBackgroundColor": "#ffffff"},
        "files": {},
    }


def generate(contract):
    model = build_model(contract)
    diagram = render_mermaid(model)
    mmd, exc = (os.path.join(BASE, contract[k]) for k in ("mmd", "exc"))

    with open(mmd, "w") as f:
        f.write(diagram + "\n")
    scene = render_excalidraw(model)
    with open(exc, "w") as f:
        json.dump(scene, f, indent=2)
        f.write("\n")

    print(
        f"{contract['root_class']}: wrote {contract['exc']} and {contract['mmd']} "
        f"({len(model['classes'])} classes, "
        f"{len(scene['elements'])} excalidraw elements)",
        file=sys.stderr,
    )


def main():
    for contract in CONTRACTS:
        generate(contract)


if __name__ == "__main__":
    main()
