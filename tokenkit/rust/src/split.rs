// The order of these matches follows tiktoken-go's o200k_base and
// cl100k_base patterns. Operate on borrowed UTF-8 slices, without allocating
// a match object or a string for every piece.
use super::Encoding;

fn class(c: char) -> u8 {
    include_bytes!(concat!(env!("OUT_DIR"), "/classes"))[c as usize]
}

fn letter(c: char) -> bool {
    matches!(class(c), b'U' | b'L' | b'O')
}

// Same cut positions as the Go fallback, including a multi-byte character
// straddling the limit. Numbers are already grouped in threes.
pub fn chunks(text: &str, limit: usize, mut emit: impl FnMut(&str)) {
    let mut previous = 0;
    let mut start = 0;
    let mut run = 0;
    for (i, c) in text.char_indices() {
        let kind = match class(c) {
            b'U' | b'L' | b'O' | b'M' => b'L',
            other => other,
        };
        if kind != previous {
            previous = kind;
            run = i;
        } else if kind != b'N' && i - run >= limit {
            emit(&text[start..i]);
            start = i;
            run = i;
        }
    }
    emit(&text[start..]);
}

fn contraction(text: &str) -> usize {
    match text.as_bytes() {
        [b'\'', b's' | b'S' | b't' | b'T' | b'm' | b'M' | b'd' | b'D', ..] => 2,
        [b'\'', b'r' | b'R' | b'v' | b'V', b'e' | b'E', ..]
        | [b'\'', b'l' | b'L', b'l' | b'L', ..] => 3,
        _ if text.starts_with("'ſ") => 3,
        _ => 0,
    }
}

// o200k tries upper* lower+ before upper+ lower*. Uncased letters and
// combining marks belong to both sets. If only capitals follow the last
// such character, the first alternative backtracks to it ("中文API").
fn o200k_word(text: &str) -> usize {
    let tail = text.trim_start_matches(|c| matches!(class(c), b'U' | b'O' | b'M'));
    let rest = tail.trim_start_matches(|c| matches!(class(c), b'L' | b'O' | b'M'));
    let mut end = text.len() - rest.len();
    if rest.len() == tail.len() {
        end = text[..end].trim_end_matches(|c| class(c) == b'U').len();
        if end == 0 {
            end = text.len() - tail.len();
        }
    }
    if end == 0 {
        return 0;
    }
    end + contraction(&text[end..])
}

fn whitespace(text: &str) -> usize {
    // The generated Go matcher backtracks to the first CR/LF block, not
    // the last. Preserve the resulting splits on indented blank lines.
    let rest = text.trim_start_matches(|c| class(c) == b'S' && !matches!(c, '\r' | '\n'));
    if rest.starts_with(['\r', '\n']) {
        return text.len() - rest.trim_start_matches(['\r', '\n']).len();
    }
    let end = text.len() - rest.len();
    // \s+(?!\S) leaves the last space for the next piece unless at EOF.
    if !rest.is_empty() {
        if let Some((i, _)) = text[..end].char_indices().next_back() {
            if i != 0 {
                return i;
            }
        }
    }
    end
}

impl Encoding {
    pub fn piece_len(self, text: &str) -> usize {
        let first = text.chars().next().unwrap();
        if class(first) == b'N' {
            return text
                .chars()
                .take(3)
                .take_while(|&c| class(c) == b'N')
                .map(char::len_utf8)
                .sum();
        }
        if self == Self::Cl100k && first == '\'' {
            let len = contraction(text);
            if len > 0 {
                return len;
            }
        }

        // A word may start with one non-letter other than a digit or CR/LF.
        // In o200k a leading mark can be consumed by the word itself.
        let prefix = if letter(first)
            || matches!(first, '\r' | '\n')
            || (self == Self::O200k && class(first) == b'M')
        {
            0
        } else {
            first.len_utf8()
        };
        let word = &text[prefix..];
        let len = match self {
            Self::Cl100k => word.len() - word.trim_start_matches(letter).len(),
            Self::O200k => o200k_word(word),
        };
        if len > 0 {
            return prefix + len;
        }

        let symbols = text.strip_prefix(' ').unwrap_or(text);
        let rest = symbols.trim_start_matches(|c| matches!(class(c), 0 | b'M'));
        if rest.len() != symbols.len() {
            let rest = rest.trim_start_matches(|c| {
                matches!(c, '\r' | '\n') || (self == Self::O200k && c == '/')
            });
            return text.len() - rest.len();
        }
        whitespace(text)
    }
}
