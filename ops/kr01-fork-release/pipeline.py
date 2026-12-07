#!/usr/bin/env python3
"""Trusted release evidence and single-live deployment transport."""
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tarfile
import urllib.request

REPO = "karlorz/CLIProxyAPI"
TAG = re.compile(r"v\d+\.\d+\.\d+-\d+")
SHA = re.compile(r"[0-9a-f]{40}")


def require(value, message):
    if not value:
        raise RuntimeError(message)


def gh(path):
    return json.loads(subprocess.check_output(["gh", "api", path], timeout=30))


def digest(data):
    return hashlib.sha256(data).hexdigest()


def download(asset):
    require(asset["size"] < 100_000_000, "asset too large")
    request = urllib.request.Request(asset["browser_download_url"])
    with urllib.request.urlopen(request, timeout=30) as response:
        data = response.read(100_000_001)
    require(len(data) == asset["size"], "asset size mismatch")
    require(asset.get("digest") == "sha256:" + digest(data), "GitHub asset digest mismatch")
    return data


def tag_sha(tag):
    obj = gh(f"repos/{REPO}/git/ref/tags/{tag}")["object"]
    for _ in range(5):
        if obj["type"] == "commit":
            return obj["sha"]
        require(obj["type"] == "tag", "invalid tag object")
        obj = gh(f"repos/{REPO}/git/tags/{obj['sha']}")["object"]
    raise RuntimeError("tag chain too deep")


def verify(run_id, out):
    require(os.environ.get("GITHUB_REPOSITORY", REPO) == REPO, "repository mismatch")
    require(str(run_id).isdigit(), "invalid run ID")
    run = gh(f"repos/{REPO}/actions/runs/{run_id}")
    workflow = gh(f"repos/{REPO}/actions/workflows/release.yaml")
    main = gh(f"repos/{REPO}/commits/main")["sha"]
    require(run["repository"]["full_name"] == REPO and
            run["head_repository"]["full_name"] == REPO, "run repository mismatch")
    require(run["workflow_id"] == workflow["id"] and
            run["path"] == ".github/workflows/release.yaml", "workflow mismatch")
    require(run["event"] == "workflow_dispatch" and run["head_branch"] == "main",
            "automatic deployment requires default-branch release dispatch")
    require(run["status"] == "completed" and run["conclusion"] == "success", "release run unsuccessful")
    require(run["head_sha"] == main, "stale release source")
    release = gh(f"repos/{REPO}/releases/latest")
    tag = release["tag_name"]
    require(TAG.fullmatch(tag), "unstable release tag")
    require(not release["draft"] and not release["prerelease"] and
            release.get("immutable") is True, "release must be published and immutable")
    source = tag_sha(tag)
    require(SHA.fullmatch(source) and source == main, "tag/source/current main mismatch")
    compare = gh(f"repos/{REPO}/compare/{source}...{main}")
    require(compare["status"] == "identical", "release ancestry mismatch")
    assets = {a["name"]: a for a in release["assets"]}
    require(len(assets) == len(release["assets"]), "duplicate asset names")
    name = f"CLIProxyAPI_{tag[1:]}_linux_aarch64.tar.gz"
    for required in (name, "checksums.txt", "kr01-manifest.json"):
        require(required in assets and assets[required]["state"] == "uploaded", "missing complete asset")
    manifest_bytes = download(assets["kr01-manifest.json"])
    manifest = json.loads(manifest_bytes)
    require(manifest["schema"] == 1 and manifest["repository"] == REPO and
            manifest["tag"] == tag and manifest["source_sha"] == source and
            manifest["run_id"] == int(run_id) and manifest["run_attempt"] == run["run_attempt"] and
            manifest["run_number"] == run["run_number"] and
            manifest["architecture"] == "aarch64" and manifest["variant"] == "default",
            "manifest provenance mismatch")
    archive = download(assets[name])
    checksums = download(assets["checksums.txt"])
    require(manifest["archive"] == name and manifest["archive_sha256"] == digest(archive) and
            manifest["checksums_sha256"] == digest(checksums), "manifest content mismatch")
    lines = checksums.decode().splitlines()
    require(sum(line == f"{digest(archive)}  {name}" for line in lines) == 1,
            "checksum entry missing or duplicated")
    require(sum(line.split()[-1] == name for line in lines if line.split()) == 1,
            "ambiguous archive checksum")
    with tarfile.open(fileobj=io.BytesIO(archive), mode="r:gz") as tf:
        members = tf.getmembers()
        require(all(m.isfile() and not m.name.startswith(("/", "~")) and
                    ".." not in Path(m.name).parts and "\\" not in m.name for m in members),
                "unsafe archive")
        binaries = [m for m in members if Path(m.name).name == "cli-proxy-api"]
        require(len(binaries) == 1 and binaries[0].size < 150_000_000, "ambiguous binary")
        binary = tf.extractfile(binaries[0]).read()
    require(binary[:6] == b"\x7fELF\x02\x01" and
            int.from_bytes(binary[18:20], "little") == 183, "expected aarch64 ELF")
    require(manifest["binary_sha256"] == digest(binary), "binary digest mismatch")
    out.mkdir(mode=0o700, parents=True, exist_ok=True)
    (out / "candidate").write_bytes(binary)
    (out / "manifest.json").write_bytes(manifest_bytes)
    return manifest


def latest_run():
    release = gh(f"repos/{REPO}/releases/latest")
    require(release.get("immutable") is True and not release["draft"] and not release["prerelease"],
            "latest stable release must be immutable")
    assets = [a for a in release["assets"] if a["name"] == "kr01-manifest.json"]
    require(len(assets) == 1, "complete release manifest missing")
    manifest = json.loads(download(assets[0]))
    require(isinstance(manifest.get("run_id"), int), "invalid manifest run ID")
    return str(manifest["run_id"])


def precheck():
    # One bounded snapshot. PR maintenance and release deployment are separate eligibility decisions.
    release = gh(f"repos/{REPO}/releases/latest")
    pulls = gh(f"repos/{REPO}/pulls?state=open&base=main&per_page=100")
    candidates = [dict(number=p["number"], head=p["head"]["sha"], branch=p["head"]["ref"])
                  for p in pulls if p["head"]["repo"]["full_name"] == REPO and
                  p["head"]["ref"] in ("bot/upstream-sync", "bot/release-pr")]
    require(TAG.fullmatch(release["tag_name"]), "latest release tag is unstable")
    probe = "cat /root/cliproxyapi/version.txt; cat /root/cliproxyapi/asset-variant.txt; systemctl --user show cliproxyapi.service -p MainPID --value"
    result = subprocess.check_output(["ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
                                      "-o", "UpdateHostKeys=no", "-o", "ConnectTimeout=10", "kr01", probe],
                                     timeout=20, text=True).splitlines()
    require(len(result) == 3 and TAG.fullmatch("v" + result[0]) and result[1] == "default" and
            result[2].isdigit() and int(result[2]) > 0, "live baseline unreadable")
    print(json.dumps(dict(maintenance_prs=candidates, stable_tag=release["tag_name"],
                          immutable=release.get("immutable", False), live_version=result[0],
                          release_differs=release["tag_name"][1:] != result[0],
                          note="empty maintenance_prs does not skip release eligibility"), sort_keys=True))


def publish():
    tag = os.environ["RELEASE_TAG"]
    source = os.environ["SOURCE_SHA"]
    require(TAG.fullmatch(tag) and SHA.fullmatch(source), "invalid release identity")
    require(subprocess.check_output(["git", "rev-parse", f"{tag}^{{commit}}"], text=True).strip() == source,
            "release tag moved")
    name = f"CLIProxyAPI_{tag[1:]}_linux_aarch64.tar.gz"
    archive = Path("dist", name).read_bytes()
    with tarfile.open(fileobj=io.BytesIO(archive), mode="r:gz") as tf:
        member = next(m for m in tf.getmembers() if m.name == "cli-proxy-api")
        binary = tf.extractfile(member).read()
    manifest = dict(schema=1, repository=REPO, tag=tag, source_sha=source,
                    run_id=int(os.environ["GITHUB_RUN_ID"]),
                    run_attempt=int(os.environ["GITHUB_RUN_ATTEMPT"]),
                    run_number=int(os.environ["GITHUB_RUN_NUMBER"]),
                    architecture="aarch64", variant="default", archive=name,
                    archive_sha256=digest(archive), binary_sha256=digest(binary),
                    checksums_sha256=digest(Path("dist/checksums.txt").read_bytes()))
    Path("dist/kr01-manifest.json").write_text(json.dumps(manifest, sort_keys=True) + "\n")


def deploy(run_id):
    import tempfile
    require(os.environ.get("CPA_KR01_AUTO_DEPLOY") == "true", "deployment gate closed")
    require(os.environ.get("CPA_KR01_PIN_MACHINE_ID"), "missing private CPA_KR01_PIN_MACHINE_ID")
    require(sys.platform == "darwin", "production transport is Mac-only")
    root = Path(__file__).resolve().parents[2]
    current = subprocess.check_output(["git", "-C", str(root), "rev-parse", "HEAD"], text=True).strip()
    require(current == gh(f"repos/{REPO}/commits/main")["sha"], "deployment code must be reviewed current main")
    require(not subprocess.check_output(["git", "-C", str(root), "status", "--porcelain", "--untracked-files=all", "--", "ops/kr01-fork-release"], text=True),
            "deployment tooling must be clean")
    with tempfile.TemporaryDirectory(prefix="kr01-deploy-") as tmp:
        out = Path(tmp)
        manifest = verify(run_id, out)
        (out / "identity").write_text(os.environ["CPA_KR01_PIN_MACHINE_ID"])
        payload = io.BytesIO()
        with tarfile.open(fileobj=payload, mode="w") as tf:
            for name in ("candidate", "manifest.json", "identity"):
                tf.add(out / name, arcname=name, recursive=False)
            tf.add(Path(__file__).with_name("single-live.py"), arcname="single-live.py", recursive=False)
            tf.add(Path(__file__).with_name("lib") / "cpa-kr01-release.inc.sh", arcname="legacy.inc.sh", recursive=False)
        # Fixed receiver accepts only this bounded, flat deployment bundle.
        receiver = (
            "import sys,tarfile,tempfile,subprocess,pathlib,io; "
            "d=tempfile.TemporaryDirectory(prefix='cpa-kr01-'); p=pathlib.Path(d.name); "
            "b=sys.stdin.buffer.read(200000001); assert len(b)<=200000000; "
            "t=tarfile.open(fileobj=io.BytesIO(b)); m=t.getmembers(); "
            "assert len(m)==5 and {x.name for x in m}=={'candidate','manifest.json','identity','single-live.py','legacy.inc.sh'}; "
            "assert all(x.isfile() for x in m); "
            "[(p/x.name).write_bytes(t.extractfile(x).read()) for x in m]; "
            "sys.exit(subprocess.call(['python3',str(p/'single-live.py'),str(p)]))"
        )
        # Recheck currentness immediately before opening production transport.
        require(gh(f"repos/{REPO}/commits/main")["sha"] == manifest["source_sha"], "source superseded")
        command = ["ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
                   "-o", "UpdateHostKeys=no", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10",
                   "-o", "ServerAliveCountMax=3", "kr01", "python3 -c " + shlex.quote(receiver)]
        result = subprocess.run(command, input=payload.getvalue(), timeout=900)
        require(result.returncode == 0, "deployment failed or outcome unknown; inspect host receipt before retry")


if __name__ == "__main__":
    try:
        if sys.argv[1] == "publish":
            publish()
        elif sys.argv[1] == "verify":
            verify(sys.argv[2], Path(sys.argv[3]))
        elif sys.argv[1] == "precheck":
            precheck()
        elif sys.argv[1] == "deploy":
            deploy(latest_run() if sys.argv[2] == "latest" else sys.argv[2])
        else:
            raise RuntimeError("unknown command")
    except Exception as error:
        print(f"ERROR: {error}", file=sys.stderr)
        sys.exit(1)
