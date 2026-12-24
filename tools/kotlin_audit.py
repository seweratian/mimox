"""Lists Kotlin declarations of the Android app that nothing uses.

Reads the compiled classes with javap, so a call is matched to the class it
goes to and not to a name. Inlined code leaves no call behind: constants and
inline functions are looked up in the source instead. Tests do not count.

  python tools/kotlin_audit.py <kotlin classes dir> [keep file]
"""
import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
APP = ROOT / "android/app/src/main"
OWN = "io/github/seweratian/mimox/"
# Written by the compiler for every data class, enum or object.
GENERATED = re.compile(r"component\d+|copy|equals|hashCode|toString|values|valueOf|getEntries|INSTANCE|Companion")
COMPILER_CLASS = re.compile(r"\$(\d|WhenMappings|DefaultImpls|.*\$\d|.*\$inlined)")
REFERENCE = re.compile(r"// (?:Interface)?(Method|Field) (?:([\w/$]+)\.)?\"?([\w$<>-]+)\"?:")


def plain(name):
    """The source name behind default-argument, accessor and module suffixes."""
    name = re.sub(r"(\$(default|android_app_\w+|app_\w+)|(?<=\w)-[\w-]+)+$", "", name)
    return re.sub(r"^access\$(?=\w)", "", name)


def main():
    classes = pathlib.Path(sys.argv[1])
    files = sorted(str(f) for f in (classes / OWN).rglob("*.class"))
    if not files:
        sys.exit(f"no compiled classes under {classes / OWN}")
    dump = subprocess.run(["javap", "-p", "-c", "-constants", *files],
                          capture_output=True, text=True, encoding="utf8", errors="replace", check=True).stdout
    sources = {f.name: f.read_text(encoding="utf8") for f in (APP / "kotlin").rglob("*.kt")}
    words = re.findall(r"\w+", "\n".join(sources.values()))
    manifest = (APP / "AndroidManifest.xml").read_text(encoding="utf8")

    declared = {}  # (class, member) -> (kind, source file)
    supers = {}    # class -> its own supertypes
    enums = set()
    used = set()
    source = cls = member = ""
    for line in dump.splitlines():
        if m := re.match(r'Compiled from "(.+)"', line):
            source = m[1]
        elif m := re.match(r"(?!  )(?:[\w ]+ )?(?:class|interface) ([\w.$]+)(?:<.*?>+)?(.*)\{", line):
            cls, member = m[1].replace(".", "/"), ""
            supers[cls] = [s for s in re.findall(r"[\w/$]+", m[2].replace(".", "/")) if s.startswith(OWN)]
        elif line == "  static {};":
            member = "<clinit>"
        elif m := re.match(r"  \S.*?([\w$<>.-]+)\(.*\).*;$", line):
            member = "<init>" if "." in m[1] else m[1]
            if member == "$values":
                enums.add(cls)
            if not COMPILER_CLASS.search(cls) and "$" not in plain(member):
                declared.setdefault((cls, plain(member)), ("function", source))
        elif m := re.match(r"  \S.*?([\w$]+)( = .*)?;$", line):
            if not COMPILER_CLASS.search(cls) and "$" not in m[1]:
                declared[cls, m[1]] = ("constant" if m[2] else "property", source)
        elif m := REFERENCE.search(line):
            owner, name = m[2] or cls, plain(m[3])
            owner = owner.removesuffix("$DefaultImpls")
            if not owner.startswith(OWN) or m[1] == "Field" and re.search(r": put(field|static)", line):
                continue
            here = plain(member)
            if owner == cls and here in (name, getter(name)) or re.fullmatch(GENERATED, here):
                continue  # recursion, a getter reading its field, generated code
            if member == "<clinit>" and re.search(r"\$VALUES|\$values", line) or member == "$values":
                continue  # an enum listing itself
            used.add((owner, name))

    # A call through a supertype may reach the class, and the other way round.
    def related(c):
        up, todo = {c}, [c]
        while todo:
            for s in supers.get(todo.pop(), []):
                if s not in up:
                    up.add(s)
                    todo.append(s)
        return up
    lineage = {c: related(c) for c in supers}
    family = {c: lineage[c] | {d for d in supers if c in lineage[d]} for c in supers}

    kept = {}
    if len(sys.argv) > 2:
        for line in pathlib.Path(sys.argv[2]).read_text(encoding="utf8").splitlines():
            if line.startswith("android#"):
                kept[line.split(" ")[0].removeprefix("android#")] = False
    findings = []
    for (c, name), (kind, file) in sorted(declared.items()):
        if re.fullmatch(GENERATED, name):
            continue
        short = c.removeprefix(OWN).replace("/", ".").replace("$", ".")
        text = sources.get(file, "")
        if name == "<init>":
            simple = c.split("$")[-1].split("/")[-1]
            hidden = re.search(rf"(object|sealed class|sealed interface|abstract class) {simple}\b", text)
            if hidden or simple == "Companion" or simple.endswith("Kt") or f".{simple}\"" in manifest:
                continue
            label = short
        else:
            label = f"{short}.{name}"
        names = {name, getter(name)}
        if any((f, n) in used for f in family[c] for n in names):
            continue
        prop = re.sub(r"^(get|set)([A-Z])", lambda m: m[2].lower(), name)
        if (c, prop) in declared and prop != name:
            continue  # reported as the property
        if re.search(rf"override (suspend )?(fun|va[lr]) {prop}\b|override fun {name}\b", text):
            continue  # the framework calls it, or the interface is reported
        if kind == "property" and (c, "getEntries") in used and c in enums:
            continue  # looked up by its wire name
        inline = re.search(rf"inline fun (<.*?> )?(\w+\.)?{name}\b", text)
        if (kind == "constant" or inline) and words.count(name) > 1:
            continue
        if label in kept:
            kept[label] = True
            continue
        findings.append(f"android#{label}: unused {'class' if name == '<init>' else kind} ({file})")
    findings += [f"android#{k} is kept but used or gone: drop it" for k, unused in kept.items() if not unused]
    print("\n".join(findings + [f"android: {len(declared)} declarations, {len(findings)} findings"]))
    return bool(findings)


def getter(name):
    return name if name.startswith("is") else "get" + name[:1].upper() + name[1:]


if __name__ == "__main__":
    sys.exit(main())
