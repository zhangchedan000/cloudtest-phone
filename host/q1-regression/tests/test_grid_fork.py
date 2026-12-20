"""Process isolation checks for the in-house graphics calibration."""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


class GridLifecycle(unittest.TestCase):
    @unittest.skipUnless(sys.platform.startswith('linux') and shutil.which('cc'),
                         'requires a Linux C compiler and fork')
    def test_grid_fork(self):
        source = Path(__file__).resolve().with_name('grid_fork.c')
        with tempfile.TemporaryDirectory() as folder:
            exe = os.path.join(folder, 'grid-fork')
            subprocess.run(['cc', '-std=c11', '-Wall', '-Werror', '-O2',
                            str(source), '-o', exe], check=True, timeout=45)
            result = subprocess.run([exe], check=True, timeout=15,
                                    capture_output=True, text=True)
            self.assertIn('fork isolation, grid and recovery passed', result.stdout)
