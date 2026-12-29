#!/usr/bin/env python3
"""Check measured recovery evidence against the production RPO and RTO."""

import argparse
import json
from datetime import datetime, timezone
from pathlib import Path


def instant(value):
    parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    if parsed.tzinfo is None:
        raise ValueError("timestamps must include a UTC offset")
    return parsed.astimezone(timezone.utc)


def qualify(evidence, restore_report):
    if "restore_drill=passed" not in (line.strip() for line in restore_report.splitlines()):
        raise ValueError("restore drill report does not show a pass")
    if evidence.get("store_failover_passed") is not True:
        raise ValueError("store failover has not been demonstrated")
    if evidence.get("sample_job_completed") is not True:
        raise ValueError("post-recovery sample job has not completed")
    for name in ("duplicate_jobs_observed", "lost_jobs_observed"):
        value = evidence[name]
        if type(value) is not int or value < 0:
            raise ValueError(f"{name} must be a nonnegative integer")
    for name in ("backup_set", "deployment_version"):
        if not isinstance(evidence[name], str) or not evidence[name].strip():
            raise ValueError(f"{name} must be a nonempty string")
    rpo = (instant(evidence["last_accepted_at_utc"]) - instant(evidence["recovery_point_at_utc"])).total_seconds()
    rto = (instant(evidence["service_resumed_at_utc"]) - instant(evidence["incident_at_utc"])).total_seconds()
    if rpo < 0 or rto < 0:
        raise ValueError("recovery timestamps are out of order")
    result = {
        "rpo_seconds": rpo,
        "rto_seconds": rto,
        "rpo_target_seconds": 300,
        "rto_target_seconds": 3600,
        "rpo_passed": rpo <= 300,
        "rto_passed": rto <= 3600,
        "store_failover_passed": True,
        "sample_job_completed": True,
        "duplicate_jobs_observed": evidence["duplicate_jobs_observed"],
        "lost_jobs_observed": evidence["lost_jobs_observed"],
        "backup_set": evidence["backup_set"],
        "deployment_version": evidence["deployment_version"],
    }
    result["qualified"] = result["rpo_passed"] and result["rto_passed"] and result["lost_jobs_observed"] == 0
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("evidence", type=Path, help="filled recovery evidence JSON")
    parser.add_argument("restore_report", type=Path, help="output of restore-drill.sh")
    parser.add_argument("--output", type=Path, help="write qualification JSON here")
    args = parser.parse_args()
    try:
        evidence = json.loads(args.evidence.read_text())
        report = args.restore_report.read_text()
        result = qualify(evidence, report)
    except (KeyError, ValueError, OSError, json.JSONDecodeError) as exc:
        parser.error(str(exc))
    rendered = json.dumps(result, indent=2) + "\n"
    if args.output:
        args.output.write_text(rendered)
    print(rendered, end="")
    if not result["qualified"]:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
