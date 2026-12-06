# mvdan.cc/sh/v3 Patches

The MCS simulator runs SSH commands with `mvdan.cc/sh/v3/interp`, so its
results must match bash.

## interp-trap-return-exit.patch

interp runs a trap with `return` and `exit` ignored, and restores the exit
status the shell had before the trap. In bash, `return` leaves a function the
trap called, and `exit` in a trap ends the shell with that status. Scripts that
clean up in an EXIT trap rely on both. The patch clears the exit status while
the trap runs, so `return` and `exit` stop it as they stop any other code, and
keeps the trap's status when the trap exits.
