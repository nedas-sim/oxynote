---
participants: [architect, team-lead]
status: open
issues: [12]
outcome:
---

# A sample Discussion

## Topic

Whether the **mirror** should keep *one* page per file, and what
happens to `a_b*c` names. A literal \*star\*, a [link](https://example.test/a?b=1&c=2)
and <https://example.test/auto>.

## Messages

### architect → team-lead · 2026-11-24 10:00

#### View

Three things:

1. The key is the file path.
2. Tags come from GitHub state, ~~not~~ from front matter.
3. A page that was deleted is created again.

- Nested
  - deeper `code`
    1. deepest
- Back out

  With a second paragraph.

* [x] decided
* [ ] open

> Quoted, with **bold** inside.
>
> - and a list

```go
func main() {
	fmt.Println("``` inside")
}
```

```mermaid
graph TD; A-->B;
```

---

3. starts at three
4. then four

1986\. A year, not a list.

\# Not a heading, and \- not a list.
