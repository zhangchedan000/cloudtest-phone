import sqlite3
import unittest
import tempfile
import os
from pathlib import Path
from launcher_slot import BACKUP, PENDING, TMP, initialize, PREF

CHROME = 'com.android.chrome/com.google.android.apps.chrome.Main'


class StoreHome(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.addCleanup(os.chdir, os.getcwd())
        os.chdir(tmp.name)
        Path('databases').mkdir()
        PREF.parent.mkdir()
        self.db = sqlite3.connect('databases/launcher.db')
        self.addCleanup(self.db.close)
        self.db.execute('CREATE TABLE favorites (_id INTEGER PRIMARY KEY, title, intent, container, screen, cellX, cellY, spanX, spanY, itemType, profileId, rank, modified)')
        self.db.execute("INSERT INTO favorites VALUES(1,'Shop','user',-101,2,2,0,1,1,0,0,2,0)")
        self.db.commit()
        PREF.write_text('<map><int name="migration_src_hotseat_count" value="5" /><string name="migration_src_db_file">launcher.db</string></map>')

    def test_existing_icon_and_user_setting(self):
        PREF.write_text(PREF.read_text().replace('</map>', '<boolean name="pref_add_icon_to_home" value="false" /></map>'))
        original = PREF.read_bytes()
        self.assertEqual(initialize(CHROME), 'changed')
        self.assertEqual(initialize(CHROME), 'skip')
        self.assertEqual(PREF.read_bytes(), original)
        self.assertEqual(list(self.db.execute('SELECT title,screen FROM favorites ORDER BY _id')), [('Shop',2),('Chrome',1)])

    def test_missing_browser(self):
        before = PREF.read_bytes()
        self.assertEqual(initialize(''), 'missing')
        self.assertEqual(PREF.read_bytes(), before)
        self.assertTrue(PENDING.exists())
        self.assertEqual(initialize(CHROME, False), 'changed')
        self.assertFalse(PENDING.exists())
        self.assertIn('pref_add_icon_to_home', PREF.read_text())
        self.assertEqual(initialize(CHROME, False), 'skip')
        self.assertEqual(self.count(), 2)

    def count(self):
        return self.db.execute('SELECT count(*) FROM favorites').fetchone()[0]

    def test_preserve_old_and_user_edits(self):
        self.assertEqual(initialize(CHROME, False), 'skip')
        self.assertEqual(initialize(''), 'missing')
        self.db.execute("UPDATE favorites SET screen=1,cellX=1")
        self.db.commit()
        self.assertEqual(initialize(CHROME, False), 'conflict')
        self.assertEqual(self.count(), 1)
        self.assertNotIn('pref_add_icon_to_home', PREF.read_text())

        self.assertFalse(PENDING.exists())
        self.assertEqual(initialize(CHROME, False), 'skip')

    def test_interrupted_after_commit(self):
        from unittest.mock import patch
        unlink = Path.unlink

        def stop(path, *args, **kwargs):
            if path == PENDING:
                raise InterruptedError()
            return unlink(path, *args, **kwargs)

        with patch.object(Path, 'unlink', stop):
            with self.assertRaises(InterruptedError):
                initialize(CHROME)
        self.assertTrue(PENDING.exists())
        self.assertEqual(self.count(), 2)
        raw = PREF.read_bytes()
        self.assertEqual(initialize(CHROME, False), 'skip')
        self.assertFalse(PENDING.exists())
        self.assertEqual(PREF.read_bytes(), raw)
        self.assertEqual(self.count(), 2)

    def test_busy_files(self):
        before = PREF.read_bytes()
        for path in (BACKUP, TMP):
            path.write_bytes(b'other')
            self.assertEqual(initialize(CHROME), 'busy')
            self.assertEqual(self.count(), 1)
            self.assertEqual(PREF.read_bytes(), before)
            self.assertEqual(path.read_bytes(), b'other')
            path.unlink()

    def test_concurrent_writer(self):
        from unittest.mock import patch
        from launcher_slot import write_new
        raw = PREF.read_bytes()
        def concurrent(path, data):
            write_new(path, data)
            if path.name.startswith(TMP.name + "."):
                PREF.write_bytes(raw + b' ')
        with patch('launcher_slot.write_new', concurrent):
            self.assertEqual(initialize(CHROME), 'conflict')
        self.assertEqual(self.count(), 1)
        self.assertEqual(PREF.read_bytes(), raw + b' ')
        self.assertEqual(initialize(CHROME, False), 'conflict')

    def test_commit_failure(self):
        from unittest.mock import patch
        conn = sqlite3.connect
        class Failing(sqlite3.Connection):
            def commit(self):
                raise sqlite3.OperationalError('commit')
        before = PREF.read_bytes()
        with patch('launcher_slot.sqlite3.connect', lambda *a, **k: conn(*a, **k, factory=Failing)):
            with self.assertRaises(sqlite3.OperationalError):
                initialize(CHROME)
        self.assertEqual(PREF.read_bytes(), before)
        self.assertEqual(self.count(), 1)
        self.assertEqual(initialize(CHROME, False), 'changed')

    def test_full_or_unknown(self):
        before = PREF.read_bytes()
        self.db.execute("UPDATE favorites SET profileId=10")
        self.db.commit()
        self.assertEqual(initialize(CHROME), 'limited')
        self.db.execute("UPDATE favorites SET profileId=0")
        self.db.executemany("INSERT INTO favorites(container,screen,cellX,spanX,profileId) VALUES(-101,?,?,1,0)", [(0,0),(1,1),(3,3),(4,4)])
        self.db.commit()
        self.assertEqual(initialize(CHROME), 'limited')
        self.assertEqual(PREF.read_bytes(), before)
        PREF.write_bytes(before.replace(b'value="5"', b'value="6"'))
        self.assertEqual(initialize(CHROME), 'changed')
        self.assertEqual(self.db.execute("SELECT screen FROM favorites WHERE title='Chrome'").fetchone()[0], 5)

    def test_conflict_rolls_back(self):
        self.db.execute('CREATE TRIGGER other AFTER INSERT ON favorites BEGIN DELETE FROM favorites; END')
        self.assertEqual(initialize(CHROME), 'limited')
        self.assertNotIn('pref_add_icon_to_home', PREF.read_text())
        self.assertEqual(self.count(), 1)

    def test_late_preferences(self):
        from launcher_slot import WAITING
        raw = PREF.read_bytes()
        PREF.unlink()
        for _ in range(3):
            self.assertEqual(initialize(CHROME), 'busy')
        self.assertTrue(WAITING.exists())
        PREF.write_bytes(raw)
        self.assertEqual(initialize(CHROME, False), 'changed')
        self.assertEqual(self.count(), 2)
        self.assertFalse(WAITING.exists())

    def test_displaced_user_setting(self):
        import launcher_slot as slot
        from unittest.mock import patch
        exchange = slot.exchange
        selected = PREF.read_bytes().replace(b'</map>', b'<boolean name="pref_add_icon_to_home" value="false" /></map>')
        calls = []
        def race(a, b):
            if not calls:
                PREF.write_bytes(selected)
            calls.append(1)
            exchange(a, b)
        with patch.object(slot, 'exchange', race):
            self.assertEqual(initialize(CHROME), 'conflict')
        self.assertEqual(PREF.read_bytes(), selected)
        self.assertEqual(self.count(), 1)
        self.assertEqual(initialize(CHROME, False), 'conflict')
        self.assertEqual(PREF.read_bytes(), selected)
        self.assertFalse(TMP.exists())

    def check_interrupted_write(self, path):
        import launcher_slot as slot
        from unittest.mock import patch
        write = slot.write_new
        def fail(dest, data):
            if dest.name.startswith(path.name + '.'):
                write(dest, data[:10])
                raise OSError("short write")
            write(dest, data)
        with patch.object(slot, 'write_new', fail):
            with self.assertRaises(OSError):
                initialize(CHROME)
        self.assertFalse(path.exists())
        self.assertEqual(self.count(), 1)
        self.assertEqual(initialize(CHROME, False), 'changed')
        self.assertEqual(initialize(CHROME, False), 'skip')
        self.assertEqual(self.count(), 2)

    def test_journal_short_write(self):
        self.check_interrupted_write(PENDING)

    def test_pref_short_write(self):
        self.check_interrupted_write(TMP)

    def test_recover_after_exchange(self):
        import launcher_slot as slot
        from unittest.mock import patch
        exchange = slot.exchange
        def stop(a, b):
            exchange(a, b)
            raise InterruptedError()
        with patch.object(slot, 'exchange', stop):
            with self.assertRaises(InterruptedError):
                initialize(CHROME)
        self.assertTrue(PENDING.exists())
        self.assertTrue(TMP.exists())
        self.assertEqual(self.count(), 1)
        self.assertEqual(initialize(CHROME, False), 'changed')
        self.assertFalse(TMP.exists())
        self.assertEqual(self.count(), 2)
