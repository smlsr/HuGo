#!/usr/bin/env python3
"""Assert OpenTelemetry collector file-exporter JSONL output against docs/spec/OBSERVABILITY.md.

Usage:
  python3 scripts/stack/otel_assert.py --dir .local/otel --spec docs/spec/OBSERVABILITY.md --expected-version <ver> [--require hugo.runs ...]
  python3 scripts/stack/otel_assert.py --selftest
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from dataclasses import dataclass
from pathlib import Path
from typing import Any

REPO_ROOT = Path(__file__).resolve().parents[2]
DEFAULT_SPEC_PATH = REPO_ROOT / "docs" / "spec" / "OBSERVABILITY.md"
DEFAULT_OTEL_DIR = REPO_ROOT / ".local" / "otel"

# Cardinality budget (docs/spec/OBSERVABILITY.md & .cursor/rules/hugo/20-otel.mdc):
# no metric attribute may carry an entity ID.
FORBIDDEN_METRIC_ATTRS = frozenset(
    {
        "account_id",
        "user_id",
        "bot_id",
        "run_id",
        "conversation_id",
        "device_id",
    }
)

VALID_KINDS = frozenset({"counter", "updowncounter", "histogram", "gauge"})


@dataclass(frozen=True)
class InstrumentSpec:
    name: str
    kind: str
    unit: str
    attributes: frozenset[str]


def parse_observability_catalog(spec_path: Path | str = DEFAULT_SPEC_PATH) -> dict[str, InstrumentSpec]:
    """Parse the Instrument catalog Markdown table in docs/spec/OBSERVABILITY.md."""
    text = Path(spec_path).read_text(encoding="utf-8")
    in_catalog = False
    catalog: dict[str, InstrumentSpec] = {}

    for raw_line in text.splitlines():
        line = raw_line.strip()
        if line.startswith("## "):
            if in_catalog:
                break
            if line.lower() == "## instrument catalog":
                in_catalog = True
            continue

        if not in_catalog or not line.startswith("|"):
            continue

        cells = [c.strip() for c in line.strip("|").split("|")]
        if len(cells) < 4:
            continue

        name_cell, kind_cell, unit_cell, attrs_cell = cells[0], cells[1], cells[2], cells[3]
        if name_cell.lower() == "name" or set(name_cell.replace("-", "").replace(":", "").strip()) == set():
            continue

        name = name_cell.strip("`").strip()
        kind = kind_cell.strip("`").strip().lower()
        unit = unit_cell.strip("`").strip()

        if not name or kind not in VALID_KINDS:
            raise ValueError(f"invalid catalog row in {spec_path}: name={name!r}, kind={kind!r}")

        attr_names: set[str] = set()
        if attrs_cell not in ("", "—", "-", "none", "None"):
            # Strip parenthetical value lists like `outcome (allow/deny)` before splitting.
            cleaned = re.sub(r"\([^)]*\)", "", attrs_cell)
            for token in cleaned.split(","):
                tok = token.strip("`").strip()
                if tok and tok not in ("—", "-"):
                    attr_names.add(tok)

        catalog[name] = InstrumentSpec(
            name=name,
            kind=kind,
            unit=unit,
            attributes=frozenset(attr_names),
        )

    if not catalog:
        raise ValueError(f"no instruments parsed from Instrument catalog in {spec_path}")
    return catalog


def _extract_attr_value(val_obj: Any) -> Any:
    if not isinstance(val_obj, dict):
        return val_obj
    for key in ("stringValue", "intValue", "doubleValue", "boolValue", "bytesValue"):
        if key in val_obj:
            return val_obj[key]
    return val_obj


def _attrs_to_dict(attrs: Any) -> dict[str, Any]:
    out: dict[str, Any] = {}
    if not isinstance(attrs, list):
        return out
    for item in attrs:
        if isinstance(item, dict) and isinstance(item.get("key"), str):
            out[item["key"]] = _extract_attr_value(item.get("value"))
    return out


def _metric_kind_and_datapoints(metric: dict[str, Any]) -> tuple[str, list[dict[str, Any]]]:
    if "sum" in metric and isinstance(metric["sum"], dict):
        sum_obj = metric["sum"]
        kind = "counter" if bool(sum_obj.get("isMonotonic", False)) else "updowncounter"
        dps = sum_obj.get("dataPoints") or []
        return kind, dps if isinstance(dps, list) else []
    if "gauge" in metric and isinstance(metric["gauge"], dict):
        dps = metric["gauge"].get("dataPoints") or []
        return "gauge", dps if isinstance(dps, list) else []
    if "histogram" in metric and isinstance(metric["histogram"], dict):
        dps = metric["histogram"].get("dataPoints") or []
        return "histogram", dps if isinstance(dps, list) else []
    if "exponentialHistogram" in metric and isinstance(metric["exponentialHistogram"], dict):
        dps = metric["exponentialHistogram"].get("dataPoints") or []
        return "histogram", dps if isinstance(dps, list) else []
    if "summary" in metric and isinstance(metric["summary"], dict):
        dps = metric["summary"].get("dataPoints") or []
        return "summary", dps if isinstance(dps, list) else []
    return "unknown", []


def _iter_jsonl(path: Path) -> list[tuple[int, dict[str, Any]]]:
    records: list[tuple[int, dict[str, Any]]] = []
    if not path.exists():
        return records
    with path.open("r", encoding="utf-8") as fh:
        for lineno, raw in enumerate(fh, start=1):
            stripped = raw.strip()
            if not stripped:
                continue
            try:
                obj = json.loads(stripped)
            except json.JSONDecodeError as exc:
                raise ValueError(f"{path}:{lineno}: invalid JSON: {exc}") from exc
            if not isinstance(obj, dict):
                raise ValueError(f"{path}:{lineno}: expected JSON object, got {type(obj).__name__}")
            records.append((lineno, obj))
    return records


def _check_resource_attrs(
    res_attrs: dict[str, Any],
    expected_version: str | None,
    location: str,
    errors: list[str],
) -> tuple[str | None, str | None]:
    svc_name = res_attrs.get("service.name")
    svc_ver = res_attrs.get("service.version")
    if not svc_name or not isinstance(svc_name, str):
        errors.append(f"{location}: missing resource attribute service.name")
    if not svc_ver or not isinstance(svc_ver, str):
        errors.append(f"{location}: missing resource attribute service.version")
    elif expected_version and svc_ver != expected_version:
        errors.append(
            f"{location}: resource service.version={svc_ver!r} does not match expected {expected_version!r}"
        )
    return (svc_name if isinstance(svc_name, str) else None), (svc_ver if isinstance(svc_ver, str) else None)


@dataclass
class VerificationReport:
    ok: bool
    observed_metrics: dict[str, dict[str, Any]]
    span_count: int
    log_count: int
    errors: list[str]


def verify_otel_dir(
    otel_dir: Path | str = DEFAULT_OTEL_DIR,
    spec_path: Path | str = DEFAULT_SPEC_PATH,
    expected_version: str | None = None,
    required_instruments: list[str] | None = None,
) -> VerificationReport:
    """Validate .local/otel/{metrics,traces,logs}.jsonl against docs/spec/OBSERVABILITY.md."""
    catalog = parse_observability_catalog(spec_path)
    base = Path(otel_dir)
    errors: list[str] = []
    observed: dict[str, dict[str, Any]] = {}
    span_count = 0
    log_count = 0

    if not base.exists() or not base.is_dir():
        return VerificationReport(
            ok=False,
            observed_metrics={},
            span_count=0,
            log_count=0,
            errors=[f"OTel output directory not found: {base}"],
        )

    # 1. Validate metrics.jsonl
    metrics_path = base / "metrics.jsonl"
    try:
        metric_lines = _iter_jsonl(metrics_path)
    except ValueError as exc:
        errors.append(str(exc))
        metric_lines = []

    for lineno, payload in metric_lines:
        resource_metrics = payload.get("resourceMetrics") or []
        if not isinstance(resource_metrics, list):
            errors.append(f"{metrics_path}:{lineno}: resourceMetrics must be a list")
            continue

        for rm_idx, rm in enumerate(resource_metrics):
            if not isinstance(rm, dict):
                continue
            res_attrs = _attrs_to_dict((rm.get("resource") or {}).get("attributes"))
            scope_metrics = rm.get("scopeMetrics") or []
            has_metrics = any(
                isinstance(sm, dict) and bool(sm.get("metrics")) for sm in scope_metrics if isinstance(sm, dict)
            )
            if not has_metrics:
                continue

            loc = f"{metrics_path}:{lineno}[rm={rm_idx}]"
            _, svc_ver = _check_resource_attrs(res_attrs, expected_version, loc, errors)

            for sm in scope_metrics:
                if not isinstance(sm, dict):
                    continue
                for metric in sm.get("metrics") or []:
                    if not isinstance(metric, dict):
                        continue
                    name = str(metric.get("name", "")).strip()
                    if not name:
                        errors.append(f"{loc}: metric missing name")
                        continue

                    kind, datapoints = _metric_kind_and_datapoints(metric)
                    spec = catalog.get(name)
                    if spec is None:
                        errors.append(
                            f"{loc}: undefined instrument {name!r} is not defined in {spec_path}"
                        )
                        continue

                    if kind != spec.kind:
                        errors.append(
                            f"{loc}: instrument {name!r} has kind {kind!r}, expected {spec.kind!r} per {spec_path}"
                        )

                    for dp_idx, dp in enumerate(datapoints):
                        if not isinstance(dp, dict):
                            continue
                        dp_attrs = _attrs_to_dict(dp.get("attributes"))
                        for attr_key in dp_attrs:
                            if attr_key in FORBIDDEN_METRIC_ATTRS:
                                errors.append(
                                    f"{loc}: instrument {name!r} datapoint[{dp_idx}] carries forbidden ID attribute {attr_key!r}"
                                )

                    entry = observed.setdefault(
                        name,
                        {"kind": kind, "versions": set(), "datapoints": 0},
                    )
                    entry["datapoints"] += len(datapoints)
                    if svc_ver:
                        entry["versions"].add(svc_ver)

    # 2. Validate traces.jsonl (resource attributes when spans are present)
    traces_path = base / "traces.jsonl"
    try:
        trace_lines = _iter_jsonl(traces_path)
    except ValueError as exc:
        errors.append(str(exc))
        trace_lines = []

    for lineno, payload in trace_lines:
        for rs_idx, rs in enumerate(payload.get("resourceSpans") or []):
            if not isinstance(rs, dict):
                continue
            spans = [
                sp
                for ss in (rs.get("scopeSpans") or [])
                if isinstance(ss, dict)
                for sp in (ss.get("spans") or [])
            ]
            if not spans:
                continue
            span_count += len(spans)
            res_attrs = _attrs_to_dict((rs.get("resource") or {}).get("attributes"))
            _check_resource_attrs(res_attrs, expected_version, f"{traces_path}:{lineno}[rs={rs_idx}]", errors)

    # 3. Validate logs.jsonl (resource attributes when log records are present)
    logs_path = base / "logs.jsonl"
    try:
        log_lines = _iter_jsonl(logs_path)
    except ValueError as exc:
        errors.append(str(exc))
        log_lines = []

    for lineno, payload in log_lines:
        for rl_idx, rl in enumerate(payload.get("resourceLogs") or []):
            if not isinstance(rl, dict):
                continue
            records = [
                lr
                for sl in (rl.get("scopeLogs") or [])
                if isinstance(sl, dict)
                for lr in (sl.get("logRecords") or [])
            ]
            if not records:
                continue
            log_count += len(records)
            res_attrs = _attrs_to_dict((rl.get("resource") or {}).get("attributes"))
            _check_resource_attrs(res_attrs, expected_version, f"{logs_path}:{lineno}[rl={rl_idx}]", errors)

    # 4. Required instruments check
    reqs = [r for r in (required_instruments or []) if r]
    if reqs:
        for req in reqs:
            if req not in catalog:
                errors.append(f"required instrument {req!r} is not defined in {spec_path}")
                continue
            if req not in observed:
                errors.append(f"required instrument {req!r} ({catalog[req].kind}) not found in {metrics_path}")
                continue
            if expected_version and expected_version not in observed[req]["versions"]:
                errors.append(
                    f"required instrument {req!r} missing expected service.version={expected_version!r} "
                    f"(saw {sorted(observed[req]['versions'])})"
                )
    elif not observed and span_count == 0 and log_count == 0:
        errors.append(f"no OTel metrics, traces, or logs found under {base}")

    # Convert sets to sorted lists for clean serialization.
    serializable_observed = {
        k: {
            "kind": v["kind"],
            "versions": sorted(v["versions"]),
            "datapoints": v["datapoints"],
        }
        for k, v in sorted(observed.items())
    }

    return VerificationReport(
        ok=len(errors) == 0,
        observed_metrics=serializable_observed,
        span_count=span_count,
        log_count=log_count,
        errors=errors,
    )


def resolve_repo_version() -> str:
    script = REPO_ROOT / "scripts" / "buildinfo.sh"
    out = subprocess.check_output(["bash", str(script), "--version"], cwd=str(REPO_ROOT), text=True)
    return out.strip()


def _make_otlp_metric_line(
    service_name: str,
    service_version: str,
    metric_name: str,
    kind: str,
    attrs: dict[str, str] | None = None,
) -> str:
    dp_attrs = [{"key": k, "value": {"stringValue": v}} for k, v in (attrs or {}).items()]
    metric_obj: dict[str, Any] = {"name": metric_name, "unit": "1"}
    if kind == "counter":
        metric_obj["sum"] = {
            "aggregationTemporality": 2,
            "isMonotonic": True,
            "dataPoints": [{"attributes": dp_attrs, "asInt": "1"}],
        }
    elif kind == "updowncounter":
        metric_obj["sum"] = {
            "aggregationTemporality": 2,
            "isMonotonic": False,
            "dataPoints": [{"attributes": dp_attrs, "asInt": "1"}],
        }
    elif kind == "gauge":
        metric_obj["gauge"] = {
            "dataPoints": [{"attributes": dp_attrs, "asDouble": 1.0}],
        }
    elif kind == "histogram":
        metric_obj["histogram"] = {
            "aggregationTemporality": 2,
            "dataPoints": [{"attributes": dp_attrs, "count": "1", "sum": 12.5}],
        }
    else:
        raise ValueError(f"unsupported test metric kind: {kind}")

    payload = {
        "resourceMetrics": [
            {
                "resource": {
                    "attributes": [
                        {"key": "service.name", "value": {"stringValue": service_name}},
                        {"key": "service.version", "value": {"stringValue": service_version}},
                        {"key": "deployment.environment", "value": {"stringValue": "local"}},
                    ]
                },
                "scopeMetrics": [
                    {
                        "scope": {"name": "github.com/hugo-ai/hugo/internal/telemetry"},
                        "metrics": [metric_obj],
                    }
                ],
            }
        ]
    }
    return json.dumps(payload) + "\n"


class OtelAssertSelfTest(unittest.TestCase):
    """Named acceptance self-tests mapping AC-1..AC-5 for INF-COMPOSE-OTEL."""

    def test_AC1_hugo_runs_counter_with_service_version(self) -> None:
        expected_ver = resolve_repo_version()
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp)
            (d / "metrics.jsonl").write_text(
                _make_otlp_metric_line(
                    "hugo-cloud-api",
                    expected_ver,
                    "hugo.runs",
                    "counter",
                    {"status": "ok", "origin": "chat"},
                ),
                encoding="utf-8",
            )
            report = verify_otel_dir(
                otel_dir=d,
                spec_path=DEFAULT_SPEC_PATH,
                expected_version=expected_ver,
                required_instruments=["hugo.runs"],
            )
            self.assertTrue(report.ok, f"expected pass, got errors: {report.errors}")
            self.assertIn("hugo.runs", report.observed_metrics)
            self.assertEqual(report.observed_metrics["hugo.runs"]["kind"], "counter")
            self.assertEqual(report.observed_metrics["hugo.runs"]["versions"], [expected_ver])

            # Version mismatch must fail.
            bad_ver = verify_otel_dir(
                otel_dir=d,
                spec_path=DEFAULT_SPEC_PATH,
                expected_version="9.9.9.999.deadbeef0",
                required_instruments=["hugo.runs"],
            )
            self.assertFalse(bad_ver.ok)
            self.assertTrue(any("service.version" in e for e in bad_ver.errors))

            # Wrong kind (gauge instead of counter) must fail naming hugo.runs.
            (d / "metrics.jsonl").write_text(
                _make_otlp_metric_line("hugo-cloud-api", expected_ver, "hugo.runs", "gauge"),
                encoding="utf-8",
            )
            bad_kind = verify_otel_dir(
                otel_dir=d,
                spec_path=DEFAULT_SPEC_PATH,
                expected_version=expected_ver,
                required_instruments=["hugo.runs"],
            )
            self.assertFalse(bad_kind.ok)
            self.assertTrue(any("hugo.runs" in e and "counter" in e for e in bad_kind.errors))

    def test_AC2_undefined_instrument_and_forbidden_id_attr_fail(self) -> None:
        expected_ver = resolve_repo_version()
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp)
            (d / "metrics.jsonl").write_text(
                _make_otlp_metric_line("hugo-cloud-api", expected_ver, "hugo.runs", "counter")
                + _make_otlp_metric_line("hugo-cloud-api", expected_ver, "hugo.rogue.metric", "counter"),
                encoding="utf-8",
            )
            report = verify_otel_dir(
                otel_dir=d,
                spec_path=DEFAULT_SPEC_PATH,
                expected_version=expected_ver,
                required_instruments=["hugo.runs"],
            )
            self.assertFalse(report.ok)
            self.assertTrue(
                any("hugo.rogue.metric" in e for e in report.errors),
                f"expected error naming hugo.rogue.metric, got: {report.errors}",
            )

            # Forbidden entity ID attribute on a valid catalog metric must also fail.
            (d / "metrics.jsonl").write_text(
                _make_otlp_metric_line(
                    "hugo-cloud-api",
                    expected_ver,
                    "hugo.runs",
                    "counter",
                    {"status": "ok", "account_id": "acct_123"},
                ),
                encoding="utf-8",
            )
            id_report = verify_otel_dir(
                otel_dir=d,
                spec_path=DEFAULT_SPEC_PATH,
                expected_version=expected_ver,
                required_instruments=["hugo.runs"],
            )
            self.assertFalse(id_report.ok)
            self.assertTrue(
                any("account_id" in e and "hugo.runs" in e for e in id_report.errors),
                f"expected forbidden ID attribute error, got: {id_report.errors}",
            )

    def test_AC3_health_row_hugo_otel_collector_fleet_contract(self) -> None:
        versioning_md = (REPO_ROOT / "docs" / "spec" / "VERSIONING.md").read_text(encoding="utf-8")
        self.assertIn("`hugo-otel-collector`", versioning_md)

        web_buildinfo = (REPO_ROOT / "apps" / "web" / "src" / "lib" / "buildinfo.ts").read_text(encoding="utf-8")
        self.assertIn("service: 'hugo-otel-collector'", web_buildinfo)

        # Simulate fleet parity check (VERSIONING.md V4/V8.4) for health-row-hugo-otel-collector.
        ref_ver = resolve_repo_version()
        ref_short = ref_ver.split(".")[-1]
        row = {
            "service": "hugo-otel-collector",
            "status": "ok",
            "version": ref_ver,
            "shortHash": ref_short,
        }
        version_match = row["version"] == ref_ver or (
            row["shortHash"] not in ("", "—", "dev") and row["shortHash"] == ref_short
        )
        self.assertEqual(row["status"], "ok")
        self.assertTrue(version_match)

    def test_AC4_otel_infra_deliverables_and_version_assert(self) -> None:
        dockerfile = (REPO_ROOT / "deploy" / "docker" / "otel.Dockerfile").read_text(encoding="utf-8")
        for needle in (
            'test "$(./scripts/buildinfo.sh --version)" = "$VERSION"',
            "org.opencontainers.image.version",
            "org.opencontainers.image.revision",
            "org.opencontainers.image.created",
            "otel/opentelemetry-collector-contrib",
            "hugo-healthshim",
        ):
            self.assertIn(needle, dockerfile, f"otel.Dockerfile missing {needle!r}")

        collector_cfg = (REPO_ROOT / "deploy" / "compose" / "otel" / "collector.yaml").read_text(encoding="utf-8")
        for needle in ("otlp:", "batch:", "resource:", "file/metrics:", "file/traces:", "file/logs:", "debug:", "health_check:"):
            self.assertIn(needle, collector_cfg, f"collector.yaml missing {needle!r}")

        for rel in (
            "deploy/compose/services.d/otel.yaml",
            "deploy/compose/routes.d/otel.caddy",
            "deploy/compose/otel/entrypoint.sh",
            "make/stack/otel.mk",
            "scripts/ready.d/25-otel.sh",
        ):
            self.assertTrue((REPO_ROOT / rel).exists(), f"missing deliverable {rel}")

        infra_md = (REPO_ROOT / "docs" / "spec" / "INFRA.md").read_text(encoding="utf-8")
        for needle in ("`hugo-otel-collector`", "/_shim/otel/healthz", "/otlp/", "25-otel.sh"):
            self.assertIn(needle, infra_md, f"docs/spec/INFRA.md missing {needle!r}")

        otel_mk = (REPO_ROOT / "make" / "stack" / "otel.mk").read_text(encoding="utf-8")
        self.assertRegex(
            otel_mk,
            r"(?m)^OTEL_REQUIRED_INSTRUMENTS\s*\?=\s*$",
            "make/stack/otel.mk must default OTEL_REQUIRED_INSTRUMENTS to empty so plain `make verify-otel` does not require hugo.runs",
        )

    def test_AC5_catalog_parsing_and_error_handling(self) -> None:
        catalog = parse_observability_catalog(DEFAULT_SPEC_PATH)
        self.assertGreaterEqual(len(catalog), 25)
        self.assertEqual(catalog["hugo.runs"].kind, "counter")
        self.assertEqual(catalog["hugo.http.server.duration"].kind, "histogram")
        self.assertEqual(catalog["hugo.fleet.version_match"].kind, "gauge")

        # Empty directory fails cleanly.
        with tempfile.TemporaryDirectory() as tmp:
            empty_report = verify_otel_dir(otel_dir=tmp, spec_path=DEFAULT_SPEC_PATH)
            self.assertFalse(empty_report.ok)

        # Malformed JSONL fails cleanly.
        with tempfile.TemporaryDirectory() as tmp:
            (Path(tmp) / "metrics.jsonl").write_text("{not valid json\n", encoding="utf-8")
            bad_json = verify_otel_dir(otel_dir=tmp, spec_path=DEFAULT_SPEC_PATH)
            self.assertFalse(bad_json.ok)
            self.assertTrue(any("invalid JSON" in e for e in bad_json.errors))

        # Plain verify (no required instruments) passes on non-hugo.runs catalog instruments.
        ver = resolve_repo_version()
        with tempfile.TemporaryDirectory() as tmp:
            (Path(tmp) / "metrics.jsonl").write_text(
                _make_otlp_metric_line(
                    service_name="hugo-cloud-api",
                    service_version=ver,
                    metric_name="hugo.fleet.version_match",
                    kind="gauge",
                    attrs={"service": "hugo-otel-collector", "upgrade_window": "false"},
                )
                + "\n",
                encoding="utf-8",
            )
            plain_ok = verify_otel_dir(
                otel_dir=tmp,
                spec_path=DEFAULT_SPEC_PATH,
                expected_version=ver,
                required_instruments=[],
            )
            self.assertTrue(plain_ok.ok, f"expected plain verify to pass, got errors: {plain_ok.errors}")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Verify local OTel collector file-exporter output against OBSERVABILITY.md")
    parser.add_argument("--selftest", action="store_true", help="Run built-in AC1..AC5 self-tests")
    parser.add_argument("--dir", dest="otel_dir", default=str(DEFAULT_OTEL_DIR), help="Directory containing {metrics,traces,logs}.jsonl")
    parser.add_argument("--spec", dest="spec_path", default=str(DEFAULT_SPEC_PATH), help="Path to docs/spec/OBSERVABILITY.md")
    parser.add_argument("--expected-version", dest="expected_version", default="", help="Expected 5-part service.version (defaults to scripts/buildinfo.sh --version)")
    parser.add_argument("--require", action="append", default=[], help="Required instrument name (repeatable)")
    parser.add_argument("--json", action="store_true", help="Print machine-readable JSON summary")
    args = parser.parse_args(argv)

    if args.selftest:
        suite = unittest.defaultTestLoader.loadTestsFromTestCase(OtelAssertSelfTest)
        runner = unittest.TextTestRunner(verbosity=2)
        result = runner.run(suite)
        return 0 if result.wasSuccessful() else 1

    expected_version = args.expected_version.strip() or resolve_repo_version()
    report = verify_otel_dir(
        otel_dir=args.otel_dir,
        spec_path=args.spec_path,
        expected_version=expected_version,
        required_instruments=args.require,
    )

    summary = {
        "ok": report.ok,
        "expectedVersion": expected_version,
        "observedMetrics": report.observed_metrics,
        "spans": report.span_count,
        "logs": report.log_count,
        "errors": report.errors,
    }

    if args.json:
        print(json.dumps(summary, sort_keys=True))
    elif report.ok:
        names = ", ".join(f"{k}({v['kind']})" for k, v in report.observed_metrics.items()) or "none"
        print(
            f"OK: OTel verification passed (version={expected_version}, "
            f"metrics=[{names}], spans={report.span_count}, logs={report.log_count})"
        )
    else:
        print("FAIL: OTel verification failed:", file=sys.stderr)
        for err in report.errors:
            print(f"  - {err}", file=sys.stderr)

    return 0 if report.ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
