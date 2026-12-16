import { readFileSync } from "node:fs"
import { Runtime } from "./src/index.ts"

const runtime = Runtime.make({})
for (const line of readFileSync("jobs.tsv", "utf8").trim().split("\n")) {
  const [name, iterations, expected] = line.split("\t")
  const count = Number(iterations)
  const want = Number(expected)
  const source = readFileSync(`${name}.js`, "utf8")
  let i = 0

  async function run() {
    const result = await runtime.execute(name === "fresh" ? `${source}\n// ${++i}` : source)
    if (!result.ok || result.value !== want) {
      throw new Error(`${name}: expected ${want}, got ${JSON.stringify(result)}`)
    }
  }

  for (let j = 0; j < Math.max(3, Math.floor(count / 3)); j++) await run()
  for (let batch = 0; batch < 5; batch++) {
    const start = performance.now()
    for (let j = 0; j < count; j++) await run()
    console.log(name, (performance.now() - start) * 1000 / count)
  }
}
