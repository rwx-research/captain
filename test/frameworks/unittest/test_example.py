import os
import unittest
from pathlib import Path


def attempt(id):
    runs = Path(os.environ["TEST_RUNS_DIR"], id)
    first_run = not runs.exists()
    with runs.open("a") as file:
        file.write("run\n")
    assert not (first_run and id.startswith("flaky-"))


class TestExample(unittest.TestCase):
    def test_name(self):
        attempt("flaky-name")

    def test_name_too(self):
        attempt("stable-name")

    def test_flaky_row(self):
        with self.subTest("a label", id=1):
            attempt("flaky-row")

    def test_stable_row(self):
        with self.subTest("a label", id=1):
            attempt("stable-row")
