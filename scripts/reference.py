#!/usr/bin/env python3
"""Writes internal/stats/testdata/reference.json: values from SciPy that the
Go implementation must reproduce. Run it again only when a function is added:

    python3 scripts/reference.py > internal/stats/testdata/reference.json

Needs scipy. The Go code has no dependency on it; this is the independent check.
"""
import json
from scipy.stats import beta, binom, binomtest

cdf, upper, lower, mcnemar = [], [], [], []
for n, k, p in [(1, 0, 0.5), (10, 0, 0.05), (10, 3, 0.2), (59, 0, 0.05), (104, 0, 0.05),
                (140, 4, 0.05), (200, 181, 0.9), (300, 8, 0.05), (1000, 37, 0.05),
                (5000, 250, 0.05), (100000, 4900, 0.05), (1000000, 950000, 0.95), (50, 50, 0.99)]:
    cdf.append({"k": k, "n": n, "p": p, "want": float(binom.cdf(k, n, p))})
for n, k, level in [(50, 0, 0.95), (59, 0, 0.95), (140, 4, 0.995), (140, 4, 0.95), (200, 181, 0.975),
                    (84, 1, 0.995), (1000, 37, 0.995), (10, 10, 0.95), (7, 3, 0.975), (100000, 4900, 0.995)]:
    upper.append({"k": k, "n": n, "level": level,
                  "want": 1.0 if k == n else float(beta.ppf(level, k + 1, n - k))})
    lower.append({"k": k, "n": n, "level": level,
                  "want": 0.0 if k == 0 else float(beta.ppf(1 - level, k, n - k + 1))})
for b, c in [(0, 0), (1, 0), (5, 5), (14, 9), (30, 10), (3, 17), (120, 80), (0, 6)]:
    want = 1.0 if b + c == 0 else float(binomtest(min(b, c), b + c, 0.5, alternative="two-sided").pvalue)
    mcnemar.append({"b": b, "c": c, "want": want})
print(json.dumps({"binom_cdf": cdf, "upper": upper, "lower": lower, "mcnemar": mcnemar}, indent=1))
