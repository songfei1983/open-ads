"""Offline placement-only binomial models. Never publishes to serving."""
import argparse
import csv
import hashlib
import json
import math
import re
from collections import defaultdict
from pathlib import Path

import torch


def read(stream):
    groups = defaultdict(dict)
    reader = csv.DictReader(stream, delimiter="\t")
    if reader.fieldnames != ["task", "fold", "placement", "n", "positives"]:
        raise ValueError("unexpected sample schema")
    for row in reader:
        task, fold, key = row["task"], row["fold"], row["placement"]
        n, y = int(row["n"]), int(row["positives"])
        group = groups[task, fold]
        if (task not in ("ctr", "cvr") or fold not in ("train", "test")
                or not re.fullmatch("[0-9a-f]{32}", key) or key in group
                or not 0 <= y <= n or n <= 0 or None in row):
            raise ValueError("invalid or duplicate sample group")
        group[key] = (n, y)
    return groups


def fit(train):
    n, y = map(sum, zip(*train.values()))
    if not 0 < y < n:
        raise ValueError("training needs both classes")
    prior = (y + 1) / (n + 2)
    bias = math.log(prior / (1 - prior))
    counts, hits = torch.tensor(list(train.values()), dtype=torch.float64).T
    weights = torch.zeros_like(counts, requires_grad=True)
    optimizer = torch.optim.LBFGS([weights], max_iter=80, line_search_fn="strong_wolfe")

    def closure():
        optimizer.zero_grad()
        loss = torch.nn.functional.binary_cross_entropy_with_logits(
            weights + bias, hits / counts, weight=counts, reduction="sum")
        loss = loss + weights.square().sum() / 2
        loss.backward()
        return loss

    optimizer.step(closure)
    return {"bias": bias, "weights": dict(zip(train, weights.detach().tolist()))}


def metrics(rows):
    # Weighted average precision, treating tied scores as one threshold.
    scores = defaultdict(lambda: [0, 0])
    bins = defaultdict(lambda: [0, 0.0])
    loss = 0
    for p, (n, y) in rows:
        scores[p][0] += n
        scores[p][1] += y
        bins[int(p * 10)][0] += y
        bins[int(p * 10)][1] += p * n
        loss -= y * math.log(p) + (n - y) * math.log1p(-p)
    seen = hits = area = 0
    for p in sorted(scores, reverse=True):
        n, y = scores[p]
        seen += n
        hits += y
        area += y * hits / seen
    if not seen:
        return None
    return dict(n=seen, positives=hits, logloss=loss / seen,
                average_precision=area / hits if hits else None,
                ece=sum(abs(a-b) for a, b in bins.values()) / seen)


def evaluate(train, test, model):
    if not test:
        raise ValueError("missing mature test samples")
    prior = 1 / (1 + math.exp(-model["bias"]))
    rows = defaultdict(list)
    for key, counts in test.items():
        n, y = train.get(key, (0, 0))
        logit = model["bias"] + model["weights"].get(key, 0)
        for name, p in [("bucket", (y + 10 * prior) / (n + 10)),
                        ("logistic", 1 / (1 + math.exp(-logit)))]:
            for group in ("all", "known" if n else "cold", key):
                rows[name, group].append((p, counts))
    return {name: {g: metrics(rows[name, g]) for g in ["all", "known", "cold", *test]}
            for name in ("bucket", "logistic")}


def build(groups, synthetic, tenant):
    if not re.fullmatch("[0-9a-f]{32}", tenant):
        raise ValueError("invalid tenant")
    models, report = {}, {}
    for task in ("ctr", "cvr"):
        train = groups[task, "train"]
        if not train:
            raise ValueError(f"no mature {task} training rows")
        models[task] = fit(train)
        report[task] = evaluate(train, groups[task, "test"], models[task])
    payload = dict(schema=2, tenant=tenant, feature="placement_hex", synthetic=synthetic, models=models)
    raw = json.dumps(payload, sort_keys=True, allow_nan=False).encode()
    version = hashlib.sha256(raw).hexdigest()
    return raw, dict(sha256=version, synthetic=synthetic, metrics=report)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("samples", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--synthetic", action="store_true")
    parser.add_argument("--tenant", required=True)
    args = parser.parse_args()
    torch.set_num_threads(1)
    with args.samples.open() as stream:
        raw, report = build(read(stream), args.synthetic, args.tenant)
    dest = args.output / report["sha256"]
    dest.mkdir(parents=True, exist_ok=True)
    (dest / "model.json").write_bytes(raw)
    (dest / "report.json").write_text(json.dumps(report, indent=2, allow_nan=False))
    print(dest)
