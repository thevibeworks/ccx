# The house language

How a tool by thevibeworks looks, and why. ccx and cctrace carry this page and
the stylesheet that implements it (`house.css`) word for word: change both or
neither. What one product adds is in its own design notes.

The test: cover the logo, and you still know who made it.

## The idea

We make tools for people who work with coding agents. An agent writes a lot
and does a lot. A person says little, and everything follows from it. So the
person is the one thing on the page with a color.

1. **Orange is you.** What a human typed, decided or stopped. Nothing else is
   orange: not a warning, not a button, not a brand accent. In ctxboard the
   same color says that something waits for you.
2. **Ink is the machine.** Everything an agent did is printed in one ink. Its
   weight is in its height: words are low, reading is higher, running higher
   still, and changing files is the full height of the line.
3. **Hollow is not measured.** An outline means that we do not know, or that
   it happened elsewhere (a subagent). Nothing is ever drawn as zero because
   it is missing. A hatch is time in which nothing happened.

Two more colors carry meaning. **Blue** is the reader: where you are, what you
focus, what you can follow. **Red** is a failure, below the line. That is all.
Data that needs categories has five quiet inks (`--d-*`): three greys for what
a tool sets up, two greens for the work. None is near orange, red or blue.

The first rule is a check on the product as much as a style. When cctrace
painted "user messages" orange, 28% of a context window lit up, and nearly
all of it was a list the client had posted in the user's name. The person had
written less than 1%. If something is orange and no human did it, the bug is
in the data.

## The tape

A run is a strip of cells. It is the signature of the house, and it is the
same strip everywhere: across the top of a session, beside each run in a
list, in a terminal, in the marks.

- A prompt is an orange cell, full height.
- A step is as wide as it took and as tall as it touched the world. Shell
  commands are read for that: `ls` is low, `sed -i` is high.
- In a list the strip is at most 40 cells of equal width: the run's shape.
  You learn to recognise a session by it before you read its title.
- ccx takes it from the transcript and cctrace from the wire, on one scale
  (`parser/shape.go`, `src/shape.ts`), so one session has one shape.

## The mark

A name in lowercase mono, and the orange cell after it: `ccx▮` `cctrace▮`.
The cell is you, at the prompt. In a terminal it is the character U+25AE in
orange (`38;5;208`); without color it is still the cell.

As an icon, three cells on ink. ccx's stand: a record. cctrace's lie one after
another: calls on a wire. A new tool gets its own arrangement of the same
three, the first one orange.

## The material

Steel frame, paper, ink. The frame (`--rack`) holds what you steer by: the
bar, the tape, the outline. The paper (`--sheet`) holds what you read. An open
tab is the paper showing through the frame.

- A choice among several is printed in reverse: paper on ink.
- A turn starts under a hairline of ink, with its number in an orange key in
  the margin. Its text is the heading of what follows.
- Corners: 4px on controls, 2px on cells and keys, none on rows. One shadow,
  for menus, while they are open.
- Rules between rows, no cards. No gradients, no glow, no icons that repeat
  a word.

## The type

Atkinson Hyperlegible Next, and its mono. The Braille Institute drew it so
that no two characters can be mistaken for each other, which is the job here:
`I l 1`, `O 0`, `rn m`. Sans for what people and agents say. Mono for
addresses, figures and what a machine wrote. Both ship inside the product,
under the Open Font License; no page asks another host for anything. Other
scripts use the system's face.

Weights carry the hierarchy: 700 for the mark, keys and headings, 550 for a
prompt, 400 for the rest.

## The voice

- Say what was observed. "Unknown" is a value.
- Sentence case. Verbs on buttons. No exclamation marks, no emoji.
- A number has its unit and, if it is an estimate, says so.
- An address is `3.4`: prompt 3, step 4, the same in every view and both tools.

## Motion

One thing moves by itself: the cursor of a run in progress, blinking as a
terminal's does. It holds still when the reader asks for less motion.
