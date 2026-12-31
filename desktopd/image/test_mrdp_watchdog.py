import unittest
import mrdp_watchdog as wd


class TestMRDPWatchdog(unittest.TestCase):
    def test_circuit_breaker_trips_at_5_crashes_in_30s(self):
        cb = wd.CircuitBreaker(max_crashes=5, window_seconds=30.0)
        self.assertFalse(cb.record_crash(10.0))
        self.assertEqual(cb.backoff_delay(), 0.2)
        self.assertFalse(cb.record_crash(12.0))
        self.assertEqual(cb.backoff_delay(), 1.0)
        self.assertFalse(cb.record_crash(15.0))
        self.assertEqual(cb.backoff_delay(), 5.0)
        self.assertFalse(cb.record_crash(20.0))
        self.assertTrue(cb.record_crash(25.0))
        self.assertTrue(cb.degraded)

    def test_old_crashes_expire_outside_window(self):
        cb = wd.CircuitBreaker(max_crashes=5, window_seconds=30.0)
        for ts in (0.0, 1.0, 2.0, 3.0):
            self.assertFalse(cb.record_crash(ts))
        # Jump past 30s window: only 1 recent crash remains.
        self.assertFalse(cb.record_crash(50.0))
        self.assertFalse(cb.degraded)

    def test_build_argv(self):
        argv = wd.build_argv("/maclaw-rdpd", 19100, "ctr-1")
        self.assertEqual(argv, ["/maclaw-rdpd", "-listen", "0.0.0.0:19100", "-executor-id", "ctr-1"])

    def test_run_supervised_trips_breaker(self):
        calls = []
        sleeps = []

        class _Proc:
            def wait(self):
                return 1

        def _popen(argv, env=None):
            calls.append(argv)
            return _Proc()

        cb = wd.CircuitBreaker(max_crashes=5, window_seconds=30.0, marker_path="")
        degraded = wd.run_supervised(
            path="/maclaw-rdpd",
            port=19100,
            executor_id="ctr-1",
            breaker=cb,
            sleep_fn=sleeps.append,
            popen_fn=_popen,
            available_fn=lambda _: True,
        )
        self.assertTrue(degraded)
        self.assertTrue(cb.degraded)
        self.assertEqual(len(calls), 5)
        self.assertEqual(len(sleeps), 4)

    def test_xorg_config_path_missing(self):
        self.assertEqual(wd.xorg_config_path("/nonexistent/xorg-dummy.conf"), "")


if __name__ == "__main__":
    unittest.main()
