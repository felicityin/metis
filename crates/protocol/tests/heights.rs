use metis_protocol::{CommitResult, ConsensusHeight, ExecutionHeight, HeightOverflow, Heights};
use serde::Deserialize;

#[derive(Deserialize)]
struct Case {
    name: String,
    genesis: Option<u64>,
    start: [u64; 3],
    steps: Vec<Step>,
}

#[derive(Deserialize)]
struct Step {
    result: String,
    expected: Option<[u64; 3]>,
}

fn coordinates(p: Heights) -> [u64; 3] {
    [p.h.0, p.slot_number().0, p.e.0]
}

#[test]
fn height_vectors() {
    let data = include_str!("../../../spec/testvectors/heights.json");
    for case in serde_json::from_str::<Vec<Case>>(data).unwrap() {
        let mut parent = match case.genesis {
            Some(g) => Heights::genesis(ExecutionHeight(g)),
            None => Heights {
                h: ConsensusHeight(case.start[0]),
                e: ExecutionHeight(case.start[2]),
            },
        };
        assert_eq!(coordinates(parent), case.start, "{}", case.name);
        for (i, step) in case.steps.into_iter().enumerate() {
            let result = match step.result.as_str() {
                "NORMAL" => CommitResult::Normal,
                "NO_REVEAL" => CommitResult::NoReveal,
                "INVALID_PAYLOAD" => CommitResult::InvalidPayload,
                unknown => panic!("unknown fixture result {unknown}"),
            };
            let next = parent.next(result);
            assert_eq!(
                next.map(coordinates),
                step.expected.ok_or(HeightOverflow),
                "{} step {i}",
                case.name
            );
            if let Ok(next) = next {
                parent = next;
            }
        }
    }
}
