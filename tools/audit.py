"""Checks the two audit records: which product files were read, at which
version, and what implements and tests each feature of docs/SPEC.md.

    python tools/audit.py files [--strict]     file ledger
    python tools/audit.py features [--strict]  feature table
    python tools/audit.py read [--how partial] PATH...
                                               record staged files as read

A wrong record always fails. With --strict, for a release, a product file
never read or changed since, and a P0 feature that is not done, fail too.
"""

import argparse
import datetime
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
FILES = ROOT / "docs/audit/files.tsv"
FEATURES = ROOT / "docs/audit/features.tsv"
SPEC = ROOT / "docs/SPEC.md"

# What the ledger does not cover, and why. Everything else in git must be
# read.
NOT_AUDITED = [
    ("test code and test data", r"(^|/)(test|tests|testdata)/|_test\.(go|dart|py|js)$"),
    ("vendored code, upstream's", r"^controlplane/third_party/"),
    ("binary", r"\.(png|ico|jpg|webp|dat|metadb|bin)$"),
    ("lock file, checked by its tool", r"(^|/)(go\.sum|pubspec\.lock)$"),
    ("written by Flutter or Xcode", r"(^|/)[Ff]lutter/[Gg]enerated|\.(xcscheme|xcworkspacedata|xib|pbxproj)$|IDEWorkspaceChecks\.plist$|(^|/)\.metadata$"),
    ("document or licence", r"\.md$|^LICENSE$|^docs/audit/"),
    ("picture as text", r"\.svg$|/res/drawable[^/]*/ic_|^docs/images/"),
]


def rows(path, columns):
    """The table's rows; its first line names the columns."""
    lines = path.read_text(encoding="utf8").splitlines()
    if lines[0].split("\t") != columns:
        sys.exit(f"{path.name}:1: want the columns {' '.join(columns)}")
    for number, line in enumerate(lines[1:], 2):
        cells = line.split("\t")
        if len(cells) != len(columns):
            sys.exit(f"{path.name}:{number}: want {len(columns)} columns")
        yield number, cells


def staged():
    """Path to blob hash of every file in git's index."""
    out = subprocess.run(
        ["git", "ls-files", "-s", "-z"], cwd=ROOT, check=True, capture_output=True
    ).stdout.decode("utf8")
    entries = (e.split("\t", 1) for e in out.split("\0") if e)
    return {path: meta.split()[1] for meta, path in entries}


def excluded(path):
    return next((why for why, pattern in NOT_AUDITED if re.search(pattern, path)), None)


FILE_COLUMNS = ["path", "blob", "date", "how"]


def files(strict):
    blobs = staged()
    errors, ledger = [], {}
    for number, (path, blob, date, how) in rows(FILES, FILE_COLUMNS):
        where = f"files.tsv:{number}: {path}"
        if path in ledger:
            errors.append(f"{where}: listed twice")
        if path not in blobs:
            errors.append(f"{where}: not in git; remove the line")
        elif excluded(path):
            errors.append(f"{where}: not audited ({excluded(path)}); remove the line")
        if how not in ("read", "partial"):
            errors.append(f"{where}: how is read or partial, not {how!r}")
        if not re.fullmatch(r"[0-9a-f]{40}", blob) or not re.fullmatch(r"\d{4}-\d\d-\d\d", date):
            errors.append(f"{where}: bad blob or date")
        ledger[path] = (blob, how)

    product = [p for p in blobs if not excluded(p)]
    never = [p for p in product if p not in ledger]
    changed = [p for p in product if p in ledger and ledger[p][0] != blobs[p]]
    partial = [p for p in product if p in ledger and p not in changed and ledger[p][1] == "partial"]
    good = len(product) - len(never) - len(changed) - len(partial)
    print(f"## File audit\n\n{good} of {len(product)} product files were read as they are now.\n")
    for title, paths in (
        ("Never read", never),
        ("Changed since they were read", changed),
        ("Read only in part", partial),
    ):
        listing(title, paths)
    skipped = {}
    for p in blobs:
        if why := excluded(p):
            skipped[why] = skipped.get(why, 0) + 1
    listing("Not audited", [f"{n} × {why}" for why, n in skipped.items()])
    if strict and (never or changed or partial):
        errors.append("a release needs every product file read as it is")
    return errors


def listing(title, items):
    if items:
        print(f"<details><summary>{title}: {len(items)}</summary>\n")
        print("\n".join(f"- {i}" for i in items))
        print("\n</details>\n")


FEATURE_COLUMNS = ["id", "status", "code", "tests", "note"]


def names(path, name):
    """Whether the file has the code or the test called name."""
    text = (ROOT / path).read_text(encoding="utf8")
    if re.fullmatch(r"\w+", name):
        return re.search(rf"\b{name}\b", text) is not None
    return name in text


def is_test(path, name):
    """Whether the file declares the test called name."""
    text = (ROOT / path).read_text(encoding="utf8")
    if path.endswith(".go"):
        return f"func {name}(" in text
    if path.endswith(".kt"):
        return f"fun {name}(" in text
    return re.search(rf"""\b(test|testWidgets)\(\s*['"]{re.escape(name)}""", text) is not None


def references(cell, separator, found, where):
    """Checks a cell's path<separator>name list and returns its errors."""
    for reference in cell.split("; "):
        path, _, name = reference.partition(separator)
        if not name or not (ROOT / path).is_file():
            yield f"{where}: no file {path!r}, or no name after {separator}"
        elif not found(path, name):
            yield f"{where}: {path} has no {name!r}"


def features(strict):
    priority = {}
    for line in SPEC.read_text(encoding="utf8").splitlines():
        if m := re.match(r"\| (F-[A-Z]+-\d+) \|(.*)", line):
            priority[m[1]] = re.search(r"\bP\d", m[2])[0]
    errors, seen, open_ = [], {}, []
    for number, (id_, status, code, tests, note) in rows(FEATURES, FEATURE_COLUMNS):
        where = f"features.tsv:{number}: {id_}"
        if id_ in seen:
            errors.append(f"{where}: listed twice")
        if id_ not in priority:
            errors.append(f"{where}: not in SPEC.md")
        seen[id_] = status
        if status not in ("done", "partial", "missing"):
            errors.append(f"{where}: status {status!r}")
        if status == "missing":
            if code or tests:
                errors.append(f"{where}: missing, yet has code or tests")
        else:
            errors += references(code, "#", names, where)
            # "device": only a person with the device can check it.
            automatic = "; ".join(t for t in tests.split("; ") if t != "device")
            if automatic:
                errors += references(automatic, "::", is_test, where)
            elif tests != "device":
                errors.append(f"{where}: no test, and not marked device")
        if status != "done":
            if not note:
                errors.append(f"{where}: say what is missing")
            open_.append(f"{id_} ({priority.get(id_)}, {status}): {note}")
    errors += [f"features.tsv: {i} of SPEC.md has no line" for i in priority if i not in seen]

    print(f"## Features\n\n{len(seen) - len(open_)} of {len(priority)} features of SPEC.md are done.\n")
    listing("Not done", open_)
    if strict and any(seen.get(i) != "done" for i, p in priority.items() if p == "P0"):
        errors.append("a release needs every P0 feature done")
    return errors


def read(paths, how):
    blobs, today = staged(), datetime.date.today().isoformat()
    ledger = {cells[0]: cells for _, cells in rows(FILES, FILE_COLUMNS)}
    for path in paths:
        if path not in blobs or excluded(path):
            sys.exit(f"{path}: not a product file in git")
        ledger[path] = [path, blobs[path], today, how]
    lines = ["\t".join(c) for c in [FILE_COLUMNS, *(ledger[p] for p in sorted(ledger))]]
    FILES.write_text("\n".join(lines) + "\n", encoding="utf8", newline="\n")


def main():
    sys.stdout.reconfigure(encoding="utf8")
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    for name in ("files", "features"):
        commands.add_parser(name).add_argument("--strict", action="store_true")
    record = commands.add_parser("read")
    record.add_argument("--how", choices=("read", "partial"), default="read")
    record.add_argument("paths", nargs="+")
    args = parser.parse_args()
    if args.command == "read":
        read(args.paths, args.how)
        return
    errors = {"files": files, "features": features}[args.command](args.strict)
    for e in errors:
        print(e, file=sys.stderr)
    sys.exit(bool(errors))


if __name__ == "__main__":
    main()
