import datetime as dt
import unittest
from unittest.mock import patch

import maintain as m


DAY = dt.datetime(2026, 12, 24, 2, 15, tzinfo=m.BJ)
NAME = "idx_capability_trace_retention"
KEY = "powerx_pro." + NAME


def row(**values):
    base = dict(db="powerx_pro", name=NAME, cluster="1", database=2, oid=3, node=4,
                table_oid=5, ddl=m.definition(NAME), constraints=0, size=600*m.MIB,
                healthy=True, fresh=True, width=64, rows=500000)
    return dict(base, **values)


def observed():
    state = {}
    for days in (2, 1, 0):
        m.record(state, [row()], DAY - dt.timedelta(days=days))
    return state


class Policy(unittest.TestCase):
    def test_thresholds(self):
        self.assertGreater(m.saving(row()), 128*m.MIB)
        for fields in (dict(size=255*m.MIB), dict(size=270*m.MIB, rows=800000),
                       dict(rows=2100000), dict(width=None), dict(rows=0),
                       dict(fresh=False), dict(healthy=False), dict(ddl="changed"),
                       dict(name='invalid"'), dict(size=0)):
            self.assertEqual(m.saving(row(**fields)), 0, fields)

    def test_sql_boundary(self):
        for name in m.KEYS:
            text = m.statement(row(name=name, ddl=m.definition(name)))
            self.assertIn("pg_try_advisory_lock", text)
            self.assertIn("pg_stat_progress_vacuum", text)
            self.assertIn("\\gset", text)
            self.assertIn(f'REINDEX INDEX CONCURRENTLY public."{name}"', text)
            self.assertNotIn("DROP", text)
            self.assertNotIn("BEGIN", text)
        with self.assertRaises(KeyError):
            m.statement(row(name='evil";'))
        with self.assertRaises(RuntimeError):
            m.statement(row(ddl="changed"))

    def test_beijing(self):
        for h, minute, allowed in [(1,59,False),(2,0,True),(5,49,True),(5,50,False),(6,0,False),(12,0,False)]:
            instant = DAY.replace(hour=h,minute=minute).astimezone(dt.timezone.utc)
            self.assertEqual(m.select_index(observed(), instant), KEY if allowed else None)

    def test_same_day_or_gap(self):
        state = {}
        for days in (3, 3, 1, 0, 0):
            m.record(state, [row()], DAY - dt.timedelta(days=days))
        self.assertIsNone(m.select_index(state, DAY))
        self.assertEqual(state["observations"][KEY]["days"], 2)

    def test_reset(self):
        for fields in (dict(cluster="2"),dict(node=6),dict(oid=5),dict(fresh=False),dict(size=10*m.MIB)):
            state = observed()
            clock = DAY + dt.timedelta(days=1)
            m.record(state, [row(**fields)], clock)
            self.assertIsNone(m.select_index(state, clock))

    def test_cooldown_and_interruption(self):
        state = observed()
        state["cooldown"] = {KEY: DAY.timestamp() - 7*86400 + 1}
        self.assertIsNone(m.select_index(state, DAY))
        self.assertEqual(m.select_index(state, DAY+dt.timedelta(seconds=1)), KEY)
        state.pop("cooldown")
        self.assertIsNone(m.select_index(dict(state, pending={"target":KEY}), DAY))
        self.assertIsNone(m.select_index(dict(state, last_day=str(DAY.date())), DAY))

    def test_postcheck(self):
        m.verify(row(), row(oid=11,node=22))
        for change in (dict(ddl="other"),dict(constraints=1),dict(healthy=False),dict(oid=3),dict(node=4)):
            with self.assertRaises(RuntimeError):
                m.verify(row(), row(**dict({"oid":11,"node":22},**change)))

    def test_admission(self):
        with patch.object(m.shutil, "disk_usage") as disk, patch.object(m.Path, "read_text",
                return_value="some\nfull avg10=0.0"), patch.object(m.os, "getloadavg",return_value=(0,0,0)):
            disk.return_value.free = 12*1024*m.MIB
            self.assertEqual(m.resources(512*m.MIB, dict(wal=300*m.MIB)),0)
            with self.assertRaises(RuntimeError):
                m.resources(512*m.MIB,dict(wal=896*m.MIB))
            with self.assertRaises(RuntimeError):
                m.resources(2*1024*m.MIB,dict(wal=200*m.MIB))
            with self.assertRaises(RuntimeError):
                m.resources(512*m.MIB,dict(wal=200*m.MIB,lsn=1024*m.MIB),0)

    def exercise(self, failure=False, stale=False, first=False, refused=False):
        state = {} if first else observed()
        # A second, smaller eligible index must not trigger a second DDL statement.
        for days in (2, 1, 0):
            if not first:
                m.record(state, [row(),row(db="powerx_dev", database=8, size=300*m.MIB)],
                         DAY-dt.timedelta(days=days))
        binding = dict(cluster="1", powerx_pro=2, powerx_dev=8)
        dev = row(db="powerx_dev",database=8,size=300*m.MIB)
        after = row(oid=101,node=102,size=42*m.MIB)
        with patch.object(m, "now", return_value=DAY), patch.object(m, "save"), \
                patch.object(m, "catalog", side_effect=[[row()],[dev],[row(node=10 if stale else 4)],[after]]), \
                patch.object(m, "inspect_host",return_value={"powerx_pro":{"lsn":0}}), \
                patch.object(m, "resources"), patch.object(m,"rebuild") as run:
            run.return_value = not refused
            if failure:
                run.side_effect = RuntimeError("failure")
            if failure or stale:
                with self.assertRaises(RuntimeError):
                    m.daily(binding, state)
            else:
                m.daily(binding, state)
            if stale or first:
                run.assert_not_called()
                return
            run.assert_called_once_with(row(),binding,0)
            if refused:
                self.assertNotIn("pending",state)
                self.assertNotIn("cooldown",state)
                self.assertIsNone(m.select_index(state, DAY))
                tomorrow = DAY + dt.timedelta(days=1)
                m.record(state, [row()], tomorrow)
                self.assertEqual(m.select_index(state, tomorrow), KEY)
            elif failure:
                self.assertIn("pending",state)
                with self.assertRaisesRegex(RuntimeError,"manual_review"):
                    m.daily(binding, state)
            else:
                self.assertNotIn("pending",state)
                self.assertEqual(state["history"][0]["saved_bytes"],558*m.MIB)
                self.assertIn(KEY,state["cooldown"])

    def test_one_per_host(self):
        self.exercise()

    def test_interrupted(self):
        self.exercise(failure=True)

    def test_replaced(self):
        self.exercise(stale=True)

    def test_first_day(self):
        self.exercise(first=True)

    def test_guard_refusal_allows_next_night(self):
        self.exercise(refused=True)

    def test_psql_results(self):
        with patch.object(m.subprocess, "Popen") as popen, patch.object(m, "query") as query:
            child = popen.return_value.__enter__.return_value
            child.wait.return_value = 0
            for output, expected in [("skipped\n",False),("rebuilt\n",True)]:
                child.stdout.read.return_value = output
                self.assertEqual(m.rebuild(row(), {}, 0), expected)
            query.assert_not_called()
            child.stdout.read.return_value = ""
            with self.assertRaisesRegex(RuntimeError, "unconfirmed"):
                m.rebuild(row(), {}, 0)

    def test_abort_own_session(self):
        with patch.object(m.subprocess, "Popen") as popen, patch.object(m, "query") as query, \
                patch.object(m, "inspect_host", side_effect=RuntimeError("unhealthy")):
            child = popen.return_value.__enter__.return_value
            child.wait.side_effect = m.subprocess.TimeoutExpired("psql", 3)
            with self.assertRaisesRegex(RuntimeError, "unhealthy"):
                m.rebuild(row(), {}, 0)
            sql = query.call_args.args[1]
            self.assertIn("pg_cancel_backend",sql)
            self.assertIn("query LIKE 'REINDEX INDEX CONCURRENTLY%'",sql)
            self.assertIn("application_name='px_reindex_",sql)
            self.assertNotIn("terminate",sql)
