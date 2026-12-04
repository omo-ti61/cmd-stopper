CMD_STOPPER_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [[ -f "$HOME/.config/cmd-stopper/env" ]]; then
    source "$HOME/.config/cmd-stopper/env"
fi

if ! pgrep -f "cmd-stopper --daemon" >/dev/null 2>&1; then
    mkdir -p "$HOME/.config/cmd-stopper" && chmod 700 "$HOME/.config/cmd-stopper"
    nohup "$CMD_STOPPER_DIR/cmd-stopper" --daemon >/dev/null 2>&1 & disown
fi

cmd_hook(){

    if [[ -z "${READLINE_LINE//[[:space:]]/}" ]]; then
        return
    fi

    "$CMD_STOPPER_DIR/cmd-stopper" "$READLINE_LINE"
    local status=$?
    local ans=""
    case "$status" in
        0) ;;
        2) echo "Forced Block!" 
           READLINE_LINE=""  
           ;;      
        *) stty icanon echo icrnl
           read -r -p "Are you sure? (y/N): " ans
           if [[ "$ans" != "y" ]]; then
               echo "Blocked!"
               READLINE_LINE=""
           fi
           ;;   
    esac
}

bind -x '"\C-x\C-a": cmd_hook'
bind '"\C-x\C-e": accept-line'
bind '"\C-m": "\C-x\C-a\C-x\C-e"'
bind '"\C-j": "\C-x\C-a\C-x\C-e"'