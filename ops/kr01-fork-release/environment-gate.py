#!/usr/bin/env python3
"""Fail before environment selection if deployment protections are absent."""
import json
import sys


def validate(environment):
    rules = environment.get("protection_rules", [])
    reviewers = [rule for rule in rules if rule.get("type") == "required_reviewers"]
    if not reviewers or not reviewers[0].get("reviewers") or not reviewers[0].get("prevent_self_review"):
        raise RuntimeError("kr01-production requires reviewers and prevent_self_review")
    if environment.get("can_admins_bypass", True):
        raise RuntimeError("environment admin bypass must be disabled")
    policy = environment.get("deployment_branch_policy") or {}
    if not policy.get("custom_branch_policies"):
        raise RuntimeError("environment requires a main-only custom branch policy")


if __name__ == "__main__":
    validate(json.load(open(sys.argv[1])))
    branches = json.load(open(sys.argv[2]))
    policies = branches.get("branch_policies", [])
    if branches.get("total_count") != 1 or len(policies) != 1 or policies[0].get("name") != "main" or policies[0].get("type") != "branch":
        raise RuntimeError("environment must allow exactly the main branch")
