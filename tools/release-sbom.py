"""Generate a Syft archive SBOM with the statically linked pixel codecs."""

import json
from pathlib import Path
import subprocess
import sys


CODECS = (
    ("libjpeg-turbo", "libjpeg-turbo", "IJG AND BSD-3-Clause AND Zlib"),
    ("team-charls", "charls", "BSD-3-Clause"),
    ("uclouvain", "openjpeg", "BSD-2-Clause"),
)


def add_codecs(document, output_format, pins):
    if output_format == "spdx-json":
        radx = next(p for p in document["packages"] if p["name"] == "github.com/codeninja55/go-radx/cmd/radx")
    else:
        binary_ref = next(
            component["bom-ref"]
            for component in document["components"]
            if component["type"] == "file" and Path(component["name"]).name in ("radx", "radx.exe")
        )
        dependencies = document.setdefault("dependencies", [])
        binary = next((d for d in dependencies if d["ref"] == binary_ref), None)
        if binary is None:
            binary = {"ref": binary_ref, "dependsOn": []}
            dependencies.append(binary)

    for owner, name, license_expression in CODECS:
        version = pins[f"codec.{name}.version"]
        tag = pins.get(f"codec.{name}.tag-prefix", "") + version
        purl = f"pkg:github/{owner}/{name}@{tag}"
        if output_format == "cyclonedx-json":
            document.setdefault("components", []).append({
                "bom-ref": purl,
                "type": "library",
                "name": name,
                "version": version,
                "purl": purl,
                "licenses": [{"expression": license_expression}],
            })
            binary.setdefault("dependsOn", []).append(purl)
        else:
            package_id = f"SPDXRef-Bundled-{name}"
            document["packages"].append({
                "SPDXID": package_id,
                "name": name,
                "versionInfo": version,
                "downloadLocation": f"https://github.com/{owner}/{name}",
                "filesAnalyzed": False,
                "licenseConcluded": license_expression,
                "licenseDeclared": license_expression,
                "copyrightText": "NOASSERTION",
                "externalRefs": [{
                    "referenceCategory": "PACKAGE-MANAGER",
                    "referenceType": "purl",
                    "referenceLocator": purl,
                }],
            })
            document.setdefault("relationships", []).append({
                "spdxElementId": radx["SPDXID"],
                "relationshipType": "STATIC_LINK",
                "relatedSpdxElement": package_id,
            })


def main():
    output_format, archive, output = sys.argv[1:]
    if output_format not in ("cyclonedx-json", "spdx-json"):
        raise ValueError(f"Unsupported SBOM format: {output_format}")
    pins_path = Path(__file__).with_name("versions")
    pins = dict(
        line.split("=", 1)
        for line in pins_path.read_text(encoding="utf-8").splitlines()
        if line.startswith("codec.")
    )
    result = subprocess.run(
        ["syft", "scan", archive, "--output", output_format],
        check=True,
        stdout=subprocess.PIPE,
    )
    document = json.loads(result.stdout)
    add_codecs(document, output_format, pins)
    Path(output).write_text(json.dumps(document, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
