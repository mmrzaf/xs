package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// completionScript completes commands, options and outbound names in bash. It
// asks xs for the last two, so it cannot disagree with the installed version.
const completionScript = `_xs() {
  local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]} i=1 words
  while ((i < COMP_CWORD)) && [[ ${COMP_WORDS[i]} == -* ]]; do
    [[ ${COMP_WORDS[i]} == *=* ]] && ((i++)) || ((i += 2))
  done
  local options=("${COMP_WORDS[@]:1:i-1}") command=${COMP_WORDS[i]}
  if ((i > COMP_CWORD)); then
    [[ $prev == --service ]] || COMPREPLY=($(compgen -f -- "$cur"))
    return
  elif ((i == COMP_CWORD)); then
    words="%s help version"
  elif [[ $cur == -* ]]; then
    words=$(xs help "$command" 2>/dev/null | sed -n 's/^  -\([a-z-]*\).*/--\1/p')
  else
    case $command in
    use | probe | rm | mv) words=$(xs "${options[@]}" ls --names 2>/dev/null) ;;
    help) words="%[1]s" ;;
    add | import) COMPREPLY=($(compgen -f -- "$cur")); return ;;
    esac
  fi
  COMPREPLY=($(compgen -W "$words" -- "$cur"))
}
complete -o filenames -F _xs xs
`

func (a *app) cmdCompletion(_ context.Context, args []string) error {
	if err := a.parseNone(newFlags("completion"), args); err != nil {
		return err
	}
	commands := make([]string, 0, len(synopses))
	for command := range synopses {
		commands = append(commands, command)
	}
	slices.Sort(commands)
	fmt.Fprintf(a.out, completionScript, strings.Join(commands, " "))
	return nil
}
