use psychoscript::Runtime;
use std::time::Instant;
fn main() {
    let rt = Runtime::make();
    for line in std::fs::read_to_string("jobs.tsv").unwrap().lines() {
        let mut p = line.split('\t');
        let name = p.next().unwrap();
        let count: usize = p.next().unwrap().parse().unwrap();
        let expected: f64 = p.next().unwrap().parse().unwrap();
        let source = std::fs::read_to_string(format!("{name}.js")).unwrap();
        let mut i = 0;
        let mut run = || {
            i += 1;
            let fresh;
            let src = if name == "fresh" {
                fresh = format!("{source}\n// {i}");
                fresh.as_str()
            } else {
                source.as_str()
            };
            let result = rt.execute(src);
            assert_eq!(result.json().unwrap().as_f64(), Some(expected), "{name}");
        };
        for _ in 0..(count / 3).max(3) {
            run()
        }
        for _ in 0..5 {
            let start = Instant::now();
            for _ in 0..count {
                run()
            }
            println!(
                "{name} {}",
                start.elapsed().as_secs_f64() * 1e6 / count as f64
            );
        }
    }
}
