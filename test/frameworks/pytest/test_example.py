import os
from pathlib import Path

import pytest

NAME = """handles [a+b], (x)? it's "$5" | ok"""


def attempt(id):
    runs = Path(os.environ["TEST_RUNS_DIR"], id)
    first_run = not runs.exists()
    with runs.open("a") as file:
        file.write("run\n")
    assert not (first_run and id.startswith("flaky-"))


@pytest.mark.parametrize("id", ["flaky-name", "stable-name"], ids=[NAME, f"{NAME} too"])
def test_name(id):
    attempt(id)


@pytest.mark.parametrize("id", ["flaky-row", "stable-row"])
def test_row(id):
    attempt(id)
