const { describe, it } = require('bun:test');
const fs = require('fs');

const attempt = (id) => () => {
  const runs = `${process.env.TEST_RUNS_DIR}/${id}`;
  const firstRun = !fs.existsSync(runs);
  fs.appendFileSync(runs, 'run\n');
  if (firstRun && id.startsWith('flaky-')) throw new Error(id);
};

describe('outer', () => {
  describe('inner', () => {
    it(`handles [a+b], (x)? it's "$5" | ok`, attempt('flaky-name'));
    it(`handles [a+b], (x)? it's "$5" | ok too`, attempt('stable-name'));
  });
});

it.each(['flaky-row', 'stable-row'])('is a %s', (id) => attempt(id)());
