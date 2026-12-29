"""Checks for the production recovery qualification gate."""

import unittest

from qualify import qualify


class QualifyTest(unittest.TestCase):
    def setUp(self):
        self.evidence = {
            "backup_set": "backup-1",
            "deployment_version": "sha256:abc",
            "incident_at_utc": "2026-01-01T00:00:00Z",
            "last_accepted_at_utc": "2026-01-01T00:00:00Z",
            "recovery_point_at_utc": "2025-12-31T23:59:00Z",
            "service_resumed_at_utc": "2026-01-01T00:30:00Z",
            "store_failover_passed": True,
            "sample_job_completed": True,
            "duplicate_jobs_observed": 1,
            "lost_jobs_observed": 0,
        }

    def test_valid_record_passes(self):
        self.assertTrue(qualify(self.evidence, "restore_drill=passed\n")["qualified"])

    def test_lost_jobs_fail(self):
        self.evidence["lost_jobs_observed"] = 1
        self.assertFalse(qualify(self.evidence, "restore_drill=passed\n")["qualified"])

    def test_invalid_counts_fail(self):
        self.evidence["duplicate_jobs_observed"] = -1
        with self.assertRaises(ValueError):
            qualify(self.evidence, "restore_drill=passed\n")

    def test_failed_report_fails(self):
        with self.assertRaises(ValueError):
            qualify(self.evidence, "restore_drill=passed:false\n")


if __name__ == "__main__":
    unittest.main()
