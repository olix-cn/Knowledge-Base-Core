"""Render-only checks for App rollout strategies and documented storage topologies.

Run with Helm on PATH and PyYAML installed:
    python3 -m unittest discover -s helm/tests -v
"""

import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest

import yaml


CHART = Path(os.environ.get("HELM_CHART_DIR", Path(__file__).resolve().parents[1]))


def render(values=None):
    with tempfile.TemporaryDirectory() as directory:
        arguments = []
        for index, layer in enumerate(values if isinstance(values, list) else [values or {}]):
            path = Path(directory) / f"values-{index}.yaml"
            path.write_text(yaml.safe_dump(layer))
            arguments.extend(["-f", str(path)])
        return subprocess.run(
            [
                "helm", "template", "audit", str(CHART),
                "--namespace", "audit",
                "--set", "secrets.existingSecret=fixture-secret",
                *arguments,
            ],
            capture_output=True, text=True, encoding="utf-8",
        )


class AppStorageTests(unittest.TestCase):
    def documents(self, values=None):
        result = render(values)
        self.assertEqual(result.returncode, 0, result.stderr)
        return [doc for doc in yaml.safe_load_all(result.stdout) if doc]

    def app(self, documents):
        return next(doc for doc in documents
                    if doc["kind"] == "Deployment"
                    and doc["metadata"]["name"] == "audit-knowledge-base-core-app")

    def readme_values(self, filename):
        readme = (CHART / "README.md").read_text(encoding="utf-8")
        blocks = re.findall(r"```yaml\n(.*?)\n```", readme, re.S)
        return yaml.safe_load(next(block for block in blocks
                                   if block.startswith(f"# {filename}\n")))

    def test_explicit_rolling_update_overrides_safe_default(self):
        app = self.app(self.documents({"app": {"strategy": {
            "type": "RollingUpdate",
        }}}))
        self.assertEqual(app["spec"]["strategy"], {
            "type": "RollingUpdate",
            "rollingUpdate": {"maxSurge": 1, "maxUnavailable": 0},
        })

    def test_recreate_omits_rolling_update(self):
        app = self.app(self.documents({"app": {"strategy": {"type": "Recreate"}}}))
        self.assertEqual(app["spec"]["strategy"], {"type": "Recreate"})

    def test_custom_rolling_update_preserves_zero_and_percentage(self):
        app = self.app(self.documents({"app": {"strategy": {
            "type": "RollingUpdate",
            "rollingUpdate": {"maxSurge": 0, "maxUnavailable": "25%"},
        }}}))
        self.assertEqual(app["spec"]["strategy"]["rollingUpdate"], {
            "maxSurge": 0, "maxUnavailable": "25%",
        })

    def test_null_strategy_falls_back_to_defaults(self):
        app = self.app(self.documents({"app": {"strategy": None}}))
        self.assertEqual(app["spec"]["strategy"]["type"], "RollingUpdate")

    def test_invalid_strategy_is_rejected(self):
        result = render({"app": {"strategy": {"type": "Invalid"}}})
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("app.strategy.type must be RollingUpdate or Recreate", result.stderr)


    def test_production_storage(self):
        documents = self.documents(self.readme_values("values-production.yaml"))
        app = self.app(documents)
        pod = app["spec"]["template"]["spec"]
        self.assertFalse(any(v["name"] == "data-files" for v in pod.get("volumes", [])))
        env = {v["name"]: v.get("value") for v in pod["containers"][0]["env"]}
        self.assertEqual(env["STORAGE_TYPE"], "minio")
        self.assertEqual(env["RETRIEVE_DRIVER"], "qdrant")
        for kind in ("minio", "qdrant"):
            name = "audit-knowledge-base-core-" + kind
            self.assertTrue(any(d["kind"] == "Service" and d["metadata"]["name"] == name for d in documents))
            state = next(d for d in documents if d["kind"] == "StatefulSet" and d["metadata"]["name"] == name)
            self.assertTrue(state["spec"]["volumeClaimTemplates"])


if __name__ == "__main__":
    unittest.main()
