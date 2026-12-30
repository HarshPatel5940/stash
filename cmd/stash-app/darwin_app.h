#ifndef STASH_DARWIN_APP_H
#define STASH_DARWIN_APP_H

#include <stddef.h>

enum {
	STASH_ACTION_OPEN_OVERVIEW = 1,
	STASH_ACTION_OPEN_CLOUD    = 2,
	STASH_ACTION_OPEN_DRIVES   = 3,
	STASH_ACTION_OPEN_RESTORE  = 4,
	STASH_ACTION_BACKUP_NOW    = 5,
	STASH_ACTION_SYNC_CLOUD    = 6,
	STASH_ACTION_SYNC_DRIVES   = 7,
};

extern void stashGoMenuAction(int action);

void stash_app_run(
	const char *initialURL,
	const void *trayIconBytes,
	size_t trayIconLen,
	const void *appIconBytes,
	size_t appIconLen,
	int startInBackground
);

void stash_app_update_status(const char *headline, const char *subtitle);
void stash_app_show_tab(const char *tabName);
void stash_app_trigger_js(const char *jsCode);

#endif
