## Decisions

**The launch path is `surface launch`'s.** hc gives a program no environment from its caller, and anything on `hc run`'s command line is readable by other users. The surface service already solves both: hc is handed a bootstrap command, and the real command and environment cross a private socket. A review uses it without the worker parts: no ledger row, no pane marker, no parent.

**The record says which host and which core.** A record gains `terminalHost`. Without it, the review was started in tmux by an older version, so tmux is asked only about those records and a tmux record keeps its exact bytes. An hc record's `windowId` holds the core fingerprint and ownership tag before the start, plus the terminal's address and creation time after it, and keeps them when parked.

**The reviewer's environment drops whole families of variables.** tmux gave a review its server's environment; hc gives it the caller's, every time. A surface launch keeps the variables that name a shared server, because a worker uses them. A review uses none, so it drops the families by prefix and a new name in one needs no change here. The Claude reviewer's provider and login variables are kept by name, because it loads no settings file that would bring them back.

**The slow steps run before the record says `launching`.** Until `hc run` returns, a teardown reads such a record's review as gone, so the space lookup and the reviewer checks are not left inside that gap.

**Only the recorded core proves a review gone.** It must hold no terminal at the recorded address, or one created at another time. `surface forget` may also call a changed core wiped, because an operator asked it to about one row. Teardown deletes a workspace, so it does not: a changed core is always "could not tell".

**A launch's tag, not the PR, decides which terminal is its own.** A parked record does not block a new review of the same PR, so two terminals can carry one review label. The tag is stamped by hc as it creates the terminal and is unique per launch, so tearing down the older record never ends the newer review.

**A parked record whose host cannot tell holds no slot.** Otherwise a core that never comes back would cost one slot for good.
