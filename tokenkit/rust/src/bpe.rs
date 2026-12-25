use std::cmp::Reverse;
use std::collections::{BinaryHeap, HashMap};
use std::sync::OnceLock;

use super::Encoding;

type Vocabulary = HashMap<&'static [u8], u32>;

impl Encoding {
    pub fn vocabulary(self) -> &'static Vocabulary {
        static O200K: OnceLock<Vocabulary> = OnceLock::new();
        static CL100K: OnceLock<Vocabulary> = OnceLock::new();
        match self {
            Self::O200k => {
                O200K.get_or_init(|| load(include_bytes!(concat!(env!("OUT_DIR"), "/o200k"))))
            }
            Self::Cl100k => {
                CL100K.get_or_init(|| load(include_bytes!(concat!(env!("OUT_DIR"), "/cl100k"))))
            }
        }
    }
}

fn load(mut bytes: &'static [u8]) -> Vocabulary {
    let mut ranks = HashMap::with_capacity(bytes.len() / 8);
    while let Some((&size, rest)) = bytes.split_first() {
        let (token, tail) = rest.split_at(size as usize);
        ranks.insert(token, ranks.len() as u32);
        bytes = tail;
    }
    ranks
}

// Each live token is indexed by its initial byte offset. Merges remove
// boundaries without moving the rest of the piece. The table generator
// enforces that every token (including every merge result) fits in 255 bytes.
struct Part {
    prev_width: u8,
    width: u8,
    rank: u32,
}

#[derive(Default)]
pub struct Scratch {
    parts: Vec<Part>,
    // Lowest rank first, leftmost pair first on a tie.
    pairs: BinaryHeap<Reverse<(u32, usize)>>,
}

const NONE: u32 = u32::MAX;

impl Scratch {
    fn update(&mut self, ranks: &Vocabulary, bytes: &[u8], i: usize) {
        let j = i + self.parts[i].width as usize;
        let rank = if j < bytes.len() {
            let end = j + self.parts[j].width as usize;
            ranks.get(&bytes[i..end]).copied()
        } else {
            None
        };
        self.parts[i].rank = rank.unwrap_or(NONE);
        if let Some(rank) = rank {
            self.pairs.push(Reverse((rank, i)));
        }
    }

    pub fn count(&mut self, ranks: &Vocabulary, bytes: &[u8]) -> usize {
        if bytes.len() == 1 || ranks.contains_key(bytes) {
            return 1;
        }
        if bytes.len() == 2 {
            return 2;
        }
        self.parts.clear();
        self.parts.extend((0..bytes.len()).map(|_| Part {
            prev_width: 1,
            width: 1,
            rank: NONE,
        }));
        for i in 0..bytes.len() - 1 {
            self.update(ranks, bytes, i);
        }

        let mut count = bytes.len();
        while let Some(Reverse((rank, left))) = self.pairs.pop() {
            // A neighbouring merge may have invalidated a pending pair.
            if self.parts[left].rank != rank {
                continue;
            }
            let right = left + self.parts[left].width as usize;
            let width = self.parts[left].width + self.parts[right].width;
            self.parts[right].rank = NONE;
            self.parts[left].width = width;
            let next = left + width as usize;
            if next < bytes.len() {
                self.parts[next].prev_width = width;
            }
            self.update(ranks, bytes, left);
            if left != 0 {
                self.update(ranks, bytes, left - self.parts[left].prev_width as usize);
            }
            count -= 1;
        }
        count
    }
}
