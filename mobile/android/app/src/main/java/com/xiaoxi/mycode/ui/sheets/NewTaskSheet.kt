package com.xiaoxi.mycode.ui.sheets

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.xiaoxi.mycode.model.*
import com.xiaoxi.mycode.store.MyCodeStore
import com.xiaoxi.mycode.store.MyCodeUiState
import com.xiaoxi.mycode.ui.components.MyCodePrimaryButton
import com.xiaoxi.mycode.ui.components.MyCodeSegmented
import com.xiaoxi.mycode.ui.components.ProviderBrandIcon
import com.xiaoxi.mycode.ui.theme.LocalMyCodeL10n
import com.xiaoxi.mycode.ui.theme.LocalMyCodePalette
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun NewTaskSheet(
    store: MyCodeStore,
    state: MyCodeUiState,
    onDismiss: () -> Unit
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val scope = rememberCoroutineScope()

    var draft by remember { mutableStateOf(store.newTaskDraft()) }
    var repoMenuOpen by remember { mutableStateOf(false) }
    var permissionMenuOpen by remember { mutableStateOf(false) }
    var modelMenuOpen by remember { mutableStateOf(false) }
    var showDirPicker by remember { mutableStateOf(false) }
    var isSubmitting by remember { mutableStateOf(false) }

    val hasPrompt = draft.prompt.trim().isNotEmpty()
    val canSubmit = !isSubmitting && (draft.workspaceMode == WorkspaceMode.QUICK || draft.repoPath.isNotEmpty() || draft.repoName.isNotEmpty())
    val ctaTitle = when {
        isSubmitting -> l10n.t("newTask.ctaCreating")
        draft.workspaceMode == WorkspaceMode.WORKTREE -> if (hasPrompt) l10n.t("newTask.ctaWorktreeRun") else l10n.t("newTask.ctaWorktreeEmpty")
        draft.workspaceMode == WorkspaceMode.MAIN_REPO -> if (hasPrompt) l10n.t("newTask.ctaMainRun") else l10n.t("newTask.ctaMainEmpty")
        else -> if (hasPrompt) l10n.t("newTask.ctaQuickRun") else l10n.t("newTask.ctaQuickEmpty")
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)
    ) {
        if (showDirPicker) {
            RemoteDirectoryBrowser(
                store = store,
                initialPath = draft.repoPath,
                onBack = { showDirPicker = false },
                onSelect = { path ->
                    scope.launch {
                        val registered = runCatching { store.registerRepo(path) }.getOrNull()
                        registered?.let { store.rememberTaskRepo(it.path) }
                        val name = registered?.name ?: path.substringAfterLast('/').ifEmpty { path }
                        draft = draft.copy(
                            repoName = name,
                            repoPath = registered?.path ?: path,
                            baseBranch = registered?.baseBranch ?: "main"
                        )
                        showDirPicker = false
                    }
                }
            )
        } else {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .padding(horizontal = 18.dp)
                    .padding(bottom = 22.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp)
            ) {
                Text(l10n.t("newTask.title"), fontSize = 18.sp, fontWeight = FontWeight.Bold, color = pal.text)

                Column(
                    modifier = Modifier
                        .weight(1f, fill = false)
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(15.dp)
                ) {
                    // Workspace mode
                    Column(verticalArrangement = Arrangement.spacedBy(7.dp)) {
                        val wsLabel = if (draft.workspaceMode == WorkspaceMode.QUICK) l10n.t("newTask.workspaceMode")
                        else l10n.tf("newTask.workspaceBasedOn", mapOf("branch" to draft.baseBranch))
                        Text(wsLabel, fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                        MyCodeSegmented(
                            options = WorkspaceMode.entries,
                            selected = draft.workspaceMode,
                            onSelect = { draft = draft.copy(workspaceMode = it) },
                            labelOf = { l10n.t(it.i18nKey) }
                        )
                    }

                    // Target Repo Dropdown + Mac directory browser
                    if (draft.workspaceMode != WorkspaceMode.QUICK) {
                        Column(verticalArrangement = Arrangement.spacedBy(7.dp)) {
                            Text(l10n.t("newTask.targetRepo"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                            Box {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(12.dp))
                                        .background(pal.background)
                                        .border(1.dp, pal.border, RoundedCornerShape(12.dp))
                                        .clickable { repoMenuOpen = true }
                                        .padding(horizontal = 13.dp, vertical = 11.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(10.dp)
                                ) {
                                    Icon(Icons.Rounded.Folder, null, tint = if (draft.repoName.isEmpty()) pal.textMuted else pal.text, modifier = Modifier.size(18.dp))
                                    Column(modifier = Modifier.weight(1f)) {
                                        Text(
                                            text = draft.repoName.ifEmpty { l10n.t("newTask.selectRepoPlaceholder") },
                                            fontSize = 14.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = if (draft.repoName.isEmpty()) pal.textMuted else pal.text,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis
                                        )
                                        if (draft.repoPath.isNotEmpty()) {
                                            Text(
                                                text = draft.repoPath,
                                                fontSize = 11.sp,
                                                fontFamily = FontFamily.Monospace,
                                                color = pal.textMuted,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis
                                            )
                                        }
                                    }
                                    Icon(Icons.Rounded.UnfoldMore, null, tint = pal.textMuted, modifier = Modifier.size(16.dp))
                                }

                                DropdownMenu(
                                    expanded = repoMenuOpen,
                                    onDismissRequest = { repoMenuOpen = false },
                                    containerColor = pal.surface
                                ) {
                                    state.repos.forEach { repo ->
                                        val selected = draft.repoPath == repo.path
                                        DropdownMenuItem(
                                            text = { Text(repo.name, color = pal.text, fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal) },
                                            trailingIcon = if (selected) { { Icon(Icons.Rounded.Check, null, tint = pal.text, modifier = Modifier.size(16.dp)) } } else null,
                                            onClick = {
                                                store.rememberTaskRepo(repo.path)
                                                draft = draft.copy(repoName = repo.name, repoPath = repo.path, baseBranch = repo.baseBranch)
                                                repoMenuOpen = false
                                            }
                                        )
                                    }
                                    if (state.repos.isNotEmpty()) HorizontalDivider(color = pal.borderSubtle)
                                    DropdownMenuItem(
                                        text = { Text(l10n.t("newTask.pickOtherDir"), color = pal.text, fontWeight = FontWeight.Medium) },
                                        leadingIcon = { Icon(Icons.Rounded.CreateNewFolder, null, tint = pal.textSecondary, modifier = Modifier.size(18.dp)) },
                                        onClick = {
                                            repoMenuOpen = false
                                            showDirPicker = true
                                        }
                                    )
                                }
                            }
                        }
                    }

                    // Agent Grid synced with desktop MyCode's enabled agents
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text(l10n.t("newTask.agentSection"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                        val agents = state.enabledAgents
                        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            agents.chunked(2).forEach { rowAgents ->
                                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                    rowAgents.forEach { agent ->
                                        val selected = draft.provider == agent.provider
                                        Row(
                                            modifier = Modifier
                                                .weight(1f)
                                                .clip(RoundedCornerShape(13.dp))
                                                .background(if (selected) pal.primaryBg else pal.background)
                                                .border(1.dp, if (selected) pal.primaryBg else pal.border, RoundedCornerShape(13.dp))
                                                .clickable {
                                                    store.rememberTaskAgent(agent.provider)
                                                    draft = draft.copy(
                                                        provider = agent.provider,
                                                        permissionMode = state.permissionSelection(agent.provider),
                                                        model = if (selected) draft.model else null
                                                    )
                                                }
                                                .padding(horizontal = 12.dp, vertical = 11.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(8.dp)
                                        ) {
                                            ProviderBrandIcon(
                                                provider = agent.provider,
                                                size = 16.dp,
                                                tint = if (selected && agent.provider.isMonochrome) pal.primaryText else null
                                            )
                                            Text(
                                                text = agent.label,
                                                fontSize = 13.sp,
                                                fontWeight = FontWeight.SemiBold,
                                                color = if (selected) pal.primaryText else pal.text,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis
                                            )
                                        }
                                    }
                                    if (rowAgents.size == 1) Spacer(Modifier.weight(1f))
                                }
                            }
                        }
                    }

                    val models = state.modelsFor(draft.provider).filter { it.id.isNotEmpty() }
                    if (models.isNotEmpty()) {
                        Column(verticalArrangement = Arrangement.spacedBy(7.dp)) {
                            Text(l10n.t("model.pickerTitle"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                            Box {
                                OutlinedButton(
                                    onClick = { modelMenuOpen = true },
                                    modifier = Modifier.fillMaxWidth()
                                ) {
                                    Text(draft.model?.label ?: l10n.t("model.default"), color = pal.text, modifier = Modifier.weight(1f))
                                    Icon(Icons.Rounded.UnfoldMore, null, tint = pal.textMuted, modifier = Modifier.size(16.dp))
                                }
                                DropdownMenu(
                                    expanded = modelMenuOpen,
                                    onDismissRequest = { modelMenuOpen = false },
                                    containerColor = pal.surface
                                ) {
                                    (listOf(null) + models).forEach { model ->
                                        DropdownMenuItem(
                                            text = { Text(model?.label ?: l10n.t("model.default"), color = pal.text) },
                                            trailingIcon = if (draft.model == model) {
                                                { Icon(Icons.Rounded.Check, null, tint = pal.text, modifier = Modifier.size(16.dp)) }
                                            } else null,
                                            onClick = {
                                                draft = draft.copy(model = model)
                                                modelMenuOpen = false
                                            }
                                        )
                                    }
                                }
                            }
                        }
                    }

                    val permissions = state.permissionChoices(draft.provider)
                    if (permissions.size > 1) {
                        Box {
                            OutlinedButton(onClick = { permissionMenuOpen = true }) {
                                Text(l10n.permissionTitle(draft.permissionMode))
                                Icon(Icons.Rounded.KeyboardArrowDown, contentDescription = null)
                            }
                            DropdownMenu(
                                expanded = permissionMenuOpen,
                                onDismissRequest = { permissionMenuOpen = false },
                                containerColor = pal.surface
                            ) {
                                permissions.forEach { mode ->
                                    DropdownMenuItem(
                                        text = { Text(l10n.permissionTitle(mode), color = pal.text) },
                                        trailingIcon = if (draft.permissionMode == mode) {
                                            { Icon(Icons.Rounded.Check, null, tint = pal.text) }
                                        } else null,
                                        onClick = {
                                            store.rememberPermission(mode, draft.provider)
                                            draft = draft.copy(permissionMode = mode)
                                            permissionMenuOpen = false
                                        }
                                    )
                                }
                            }
                        }
                    }

                    // Optional Task Prompt
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(l10n.t("newTask.promptOptional"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                        OutlinedTextField(
                            value = draft.prompt,
                            onValueChange = { draft = draft.copy(prompt = it) },
                            placeholder = { Text(l10n.t("newTask.promptPlaceholder"), fontSize = 13.sp, color = pal.textMuted) },
                            minLines = 3,
                            maxLines = 5,
                            shape = RoundedCornerShape(13.dp),
                            colors = OutlinedTextFieldDefaults.colors(
                                focusedContainerColor = pal.background,
                                unfocusedContainerColor = pal.background,
                                focusedBorderColor = pal.borderStrong,
                                unfocusedBorderColor = pal.border,
                                focusedTextColor = pal.text,
                                unfocusedTextColor = pal.text
                            ),
                            modifier = Modifier.fillMaxWidth()
                        )
                    }
                }

                MyCodePrimaryButton(
                    text = ctaTitle,
                    enabled = canSubmit,
                    minHeight = 48.dp,
                    modifier = Modifier.fillMaxWidth()
                ) {
                    isSubmitting = true
                    scope.launch {
                        store.createNewTask(draft)
                        isSubmitting = false
                    }
                }
            }
        }
    }
}

@Composable
private fun RemoteDirectoryBrowser(
    store: MyCodeStore,
    initialPath: String,
    onBack: () -> Unit,
    onSelect: (String) -> Unit
) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val scope = rememberCoroutineScope()
    var listing by remember { mutableStateOf<HostDirListing?>(null) }
    var loading by remember { mutableStateOf(true) }
    var errMsg by remember { mutableStateOf<String?>(null) }

    fun load(path: String) {
        loading = true
        errMsg = null
        scope.launch {
            runCatching { store.listDirectory(path) }
                .onSuccess { listing = it; loading = false }
                .onFailure { errMsg = it.message; loading = false }
        }
    }

    LaunchedEffect(Unit) { load(initialPath) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 380.dp, max = 560.dp)
            .navigationBarsPadding()
            .padding(horizontal = 18.dp)
            .padding(bottom = 18.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            IconButton(onClick = onBack, modifier = Modifier.size(34.dp)) {
                Icon(Icons.AutoMirrored.Rounded.ArrowBack, null, tint = pal.text)
            }
            Text(l10n.t("dir.title"), fontSize = 17.sp, fontWeight = FontWeight.Bold, color = pal.text, modifier = Modifier.weight(1f))
            listing?.let { cur ->
                if (cur.parentPath.isNotEmpty() && cur.parentPath != cur.currentPath) {
                    TextButton(onClick = { load(cur.parentPath) }) {
                        Text(l10n.t("dir.parent"), color = pal.textSecondary, fontSize = 12.5.sp)
                    }
                }
            }
        }

        listing?.let { cur ->
            Text(
                text = cur.currentPath,
                fontSize = 11.5.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(10.dp))
                    .background(pal.codeBg)
                    .padding(horizontal = 10.dp, vertical = 7.dp)
            )
        }

        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            when {
                loading -> CircularProgressIndicator(modifier = Modifier.align(Alignment.Center), color = pal.text)
                errMsg != null -> Text(errMsg.orEmpty(), color = pal.danger, fontSize = 12.5.sp, modifier = Modifier.align(Alignment.Center))
                else -> {
                    val entries = listing?.entries.orEmpty()
                    LazyColumn(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        items(entries, key = { it.path }) { entry ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(pal.background)
                                    .border(1.dp, pal.borderSubtle, RoundedCornerShape(12.dp))
                                    .clickable { load(entry.path) }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp)
                            ) {
                                Icon(Icons.Rounded.Folder, null, tint = if (entry.isGitRepo) pal.success else pal.textMuted, modifier = Modifier.size(18.dp))
                                Text(entry.name, fontSize = 13.5.sp, color = pal.text, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                                if (entry.isGitRepo) {
                                    Text("Git", fontSize = 10.sp, fontWeight = FontWeight.SemiBold, color = pal.success)
                                }
                                Icon(Icons.Rounded.ChevronRight, null, tint = pal.textMuted, modifier = Modifier.size(16.dp))
                            }
                        }
                    }
                }
            }
        }

        listing?.let { cur ->
            MyCodePrimaryButton(
                text = l10n.t("dir.useCurrent"),
                minHeight = 46.dp,
                modifier = Modifier.fillMaxWidth()
            ) {
                onSelect(cur.currentPath)
            }
        }
    }
}
