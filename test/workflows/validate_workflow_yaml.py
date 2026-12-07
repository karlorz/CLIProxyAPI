#!/usr/bin/env python3
"""Verify workflow YAML without interpreting scalar `on`/`if` keys as booleans."""
from pathlib import Path
import sys
import yaml


def key(node, name):
    for index in range(0, len(node.value) - 1, 2):
        if node.value[index][0].value == name:
            return node.value[index][1]
    raise AssertionError(f"missing {name}")


def validate(path):
    document = yaml.compose(path.read_text(), Loader=yaml.BaseLoader)
    assert document and document.tag == "tag:yaml.org,2002:map", path
    key(document, "name")
    key(document, "on")
    jobs = key(document, "jobs")
    assert jobs.tag == "tag:yaml.org,2002:map" and jobs.value, path
    for job_key, job in jobs.value:
        key(job, "runs-on")
        steps = key(job, "steps")
        assert steps.tag == "tag:yaml.org,2002:seq" and steps.value, (path, job_key.value)
        for step in steps.value:
            assert key(step, "uses").value or key(step, "run").value, (path, job_key.value)
    return path.name


if __name__ == "__main__":
    root = Path(".github/workflows")
    for filename in sys.argv[1:]:
        print("workflow structure ok:", validate(root / filename))
