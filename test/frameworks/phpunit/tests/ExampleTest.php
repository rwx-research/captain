<?php

use PHPUnit\Framework\Attributes\TestWith;
use PHPUnit\Framework\TestCase;

final class ExampleTest extends TestCase
{
    private const NAME = 'handles [a/b], (x)? it\'s "$5" | ok';

    #[TestWith(['flaky-name'], self::NAME)]
    #[TestWith(['stable-name'], self::NAME . '" too')]
    #[TestWith(['stable-row'])]
    #[TestWith(['flaky-row'])]
    public function testRows(string $id): void
    {
        $runs = getenv('TEST_RUNS_DIR') . '/' . $id;
        $firstRun = !file_exists($runs);
        file_put_contents($runs, "run\n", FILE_APPEND);
        $this->assertFalse($firstRun && str_starts_with($id, 'flaky-'));
    }
}
