import datetime
import re
import subprocess
import sys


def git(*args):
    return subprocess.run(["git", *args], check=True, capture_output=True, text=True).stdout


def latest_tag():
    tags = git("tag", "-l", "v[0-9]*", "--sort=-v:refname").split()
    return tags[0] if tags else None


def next_version():
    head_subject = git("log", "-1", "--pretty=%s").strip()
    if re.match(r"chore: release v[0-9]", head_subject):
        return None
    if any(re.match(r"v[0-9]+\.", t) for t in git("tag", "--points-at", "HEAD").split()):
        return None
    tag = latest_tag()
    if tag is None:
        return "0.1.0"
    major, minor, patch = (int(part) for part in tag[1:].split("."))
    log = git("log", "--pretty=format:%s%n%b", f"{tag}..HEAD")
    if re.search(r"BREAKING CHANGE|^[a-z]+(\([^)]*\))?!:", log, re.M):
        return f"{major + 1}.0.0"
    if re.search(r"^feat(\([^)]*\))?!?:", log, re.M):
        return f"{major}.{minor + 1}.0"
    if re.search(r"^(fix|perf)(\([^)]*\))?!?:", log, re.M):
        return f"{major}.{minor}.{patch + 1}"
    return None


def update_changelog(version):
    with open("CHANGELOG.md") as f:
        text = f.read()
    match = re.search(r"^## \[Unreleased\]\n(.*?)(?=^## |\Z)", text, re.S | re.M)
    body = match.group(1).strip() if match else ""
    today = datetime.date.today().isoformat()
    section = f"## [{version}] - {today}\n\n{body}\n" if body else f"## [{version}] - {today}\n"
    if match:
        text = text[: match.start()] + "## [Unreleased]\n\n" + section + "\n" + text[match.end() :]
    else:
        text = text.rstrip() + "\n\n## [Unreleased]\n\n" + section
    with open("CHANGELOG.md", "w") as f:
        f.write(text)


def main():
    command = sys.argv[1]
    if command == "version":
        version = next_version()
        if version:
            print(version)
    elif command == "changelog":
        update_changelog(sys.argv[2])
    else:
        raise SystemExit(f"unknown command {command}")


if __name__ == "__main__":
    main()
