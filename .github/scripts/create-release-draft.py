#!/usr/bin/env python3
"""Create one owned draft with bounded retries and lost-response reconciliation."""
import json
import os
from pathlib import Path
import re
import sys
import time
import urllib.error
import urllib.request
import uuid

MAX_ATTEMPTS = 6
MAX_DELAY = 40


def api(method, path, payload=None):
    token = os.environ.get("GH_TOKEN") or os.environ.get("GITHUB_TOKEN")
    if not token:
        raise RuntimeError("GitHub token missing")
    request = urllib.request.Request(
        "https://api.github.com/" + path,
        data=json.dumps(payload).encode() if payload is not None else None,
        method=method,
        headers={"Authorization": "Bearer " + token, "Accept": "application/vnd.github+json",
                 "X-GitHub-Api-Version": "2022-11-28", "Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)


def retryable(error):
    if isinstance(error, urllib.error.HTTPError):
        return error.code in (408, 429) or 500 <= error.code < 600
    return isinstance(error, (urllib.error.URLError, TimeoutError, ConnectionError))


def find_release(request, endpoint, tag):
    # Listing with write-scoped authentication includes drafts; tag lookup excludes them.
    for page in range(1, 11):
        releases = request("GET", f"{endpoint}?per_page=100&page={page}")
        matches = [release for release in releases if release.get("tag_name") == tag]
        if len(matches) > 1:
            raise RuntimeError("duplicate release tag")
        if matches:
            return matches[0]
        if len(releases) < 100:
            return None
    raise RuntimeError("release inventory exceeds bounded lookup; inspect before creation")


def create_draft(repository, tag, source, notes, request=api, sleep=time.sleep, nonce=None):
    if repository != "karlorz/CLIProxyAPI" or not re.fullmatch(r"v\d+\.\d+\.\d+-\d+", tag) or not re.fullmatch(r"[0-9a-f]{40}", source):
        raise RuntimeError("invalid release identity")
    tag_object = request("GET", f"repos/{repository}/git/ref/tags/{tag}")["object"]
    for _ in range(5):
        if tag_object["type"] == "commit":
            break
        if tag_object["type"] != "tag":
            raise RuntimeError("invalid tag object")
        tag_object = request("GET", f"repos/{repository}/git/tags/{tag_object['sha']}")["object"]
    if tag_object["type"] != "commit" or tag_object["sha"] != source:
        raise RuntimeError("existing tag must resolve to the tested source before creation")
    marker = "<!-- cpa-draft-owner:" + (nonce or uuid.uuid4().hex) + " -->"
    body = notes + "\n\n" + marker + "\n"
    payload = dict(tag_name=tag, target_commitish=source, name=tag, body=body,
                   draft=True, prerelease=False)
    endpoint = f"repos/{repository}/releases"
    attempted_create = False
    delay = 5
    for attempt in range(1, MAX_ATTEMPTS + 1):
        try:
            existing = find_release(request, endpoint, tag)
        except urllib.error.HTTPError as error:
            if not retryable(error):
                raise
            existing = "unreadable"
        except (urllib.error.URLError, TimeoutError, ConnectionError):
            existing = "unreadable"
        if isinstance(existing, dict):
            owned = (attempted_create and existing.get("draft") is True and
                     not existing.get("prerelease") and not existing.get("immutable") and
                     existing.get("tag_name") == tag and existing.get("target_commitish") == source and
                     existing.get("name") == tag and existing.get("body") == body and
                     existing.get("assets") == [])
            if owned:
                return existing
            raise RuntimeError("existing release refused; no editing or overwriting is permitted")
        if existing is None:
            attempted_create = True
            try:
                created = request("POST", endpoint, payload)
                if (created.get("draft") is not True or created.get("body") != body or
                        created.get("tag_name") != tag or created.get("target_commitish") != source or
                        created.get("assets") != [] or created.get("immutable")):
                    raise RuntimeError("created draft response identity mismatch")
                return created
            except (urllib.error.URLError, TimeoutError, ConnectionError) as error:
                # A conflicting create may be our successful request with its response lost.
                if isinstance(error, urllib.error.HTTPError) and error.code != 422 and not retryable(error):
                    raise
        if attempt == MAX_ATTEMPTS:
            raise RuntimeError(f"draft creation unresolved after {MAX_ATTEMPTS} attempts; inspect before retry")
        print(f"GitHub draft API unresolved (attempt {attempt}/{MAX_ATTEMPTS}); retrying in {delay}s", file=sys.stderr)
        sleep(delay)
        delay = min(delay * 2, MAX_DELAY)
    raise RuntimeError("unreachable retry state")


if __name__ == "__main__":
    create_draft(os.environ["GH_REPO"], os.environ["RELEASE_TAG"],
                 os.environ["SOURCE_SHA"], Path(sys.argv[1]).read_text())
