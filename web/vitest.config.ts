/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { statSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

import { defineConfig } from 'vitest/config'
import { BaseSequencer, type TestSpecification } from 'vitest/node'

const __dirname = path.dirname(fileURLToPath(import.meta.url))

// Every runner must agree on membership, even with different local timing
// caches. Use the same inputs as the checkout, and start costly suites first.
class BalancedSequencer extends BaseSequencer {
  override async shard(files: TestSpecification[]) {
    const shard = this.ctx.config.shard
    if (!shard) return files
    const bins = Array.from({ length: shard.count }, () => ({
      weight: 0,
      files: [] as TestSpecification[],
    }))
    const weighted = files.map((file) => {
      const name = path.relative(__dirname, file.moduleId)
      // Relative cost from CI. Pure TS suites are mostly environment setup.
      const slow =
        /^(channel-configuration(-.+)?|priority-order|visual-billing-editor)\.test\.tsx$/.test(
          path.basename(name)
        )
      const weight = name.endsWith('.ts')
        ? 6
        : (slow ? 66 : 18) + statSync(file.moduleId).size / 1000
      return { file, name, weight }
    })
    weighted.sort(
      (a, b) => b.weight - a.weight || a.name.localeCompare(b.name, 'en')
    )
    for (const { file, weight } of weighted) {
      const bin = bins.reduce((a, b) => (a.weight <= b.weight ? a : b))
      bin.files.push(file)
      bin.weight += weight
    }
    return bins[shard.index - 1].files
  }

  override async sort(files: TestSpecification[]) {
    return this.ctx.config.shard ? files : super.sort(files)
  }
}

export default defineConfig({
  resolve: {
    alias: [
      { find: '@', replacement: path.resolve(__dirname, './src') },
      // The package's bundled ESM entry avoids loading thousands of modules
      // per isolated jsdom environment. Keep individual icon imports intact.
      {
        find: /^@hugeicons\/core-free-icons$/,
        replacement: '@hugeicons/core-free-icons/dist/esm/index.min',
      },
    ],
  },
  test: {
    sequence: { sequencer: BalancedSequencer },
    environment: 'jsdom',
    server: {
      deps: { inline: [/@lobehub\//, /antd-style/] },
    },
    setupFiles: ['./src/test-setup.ts'],
    // Several heavy jsdom suites (channel-configuration, visual-billing-editor)
    // legitimately take >5s per test on contended CI runners; the vitest
    // default of 5000ms fails whichever of them crosses the line first. The
    // heaviest test measures ~3.2s uncontended, so 20s keeps headroom for the
    // ~4x slowdown observed on shared runners.
    testTimeout: 20000,
    clearMocks: true,
    restoreMocks: true,
    include: [
      'src/**/*.{test,spec}.{ts,tsx}',
      'scripts/oxlint/__tests__/*.test.ts',
    ],
  },
})
