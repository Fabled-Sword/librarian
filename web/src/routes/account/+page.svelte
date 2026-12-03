<script lang="ts">
	import PageHeader from '#lib/PageHeader.svelte';
	import AccountLanguages from '#lib/AccountLanguages.svelte';
	import HardcoverAccount from '#lib/HardcoverAccount.svelte';
	import AndroidApp from '#lib/AndroidApp.svelte';
	import ReadingApps from '#lib/ReadingApps.svelte';
	import AccountPassword from '#lib/AccountPassword.svelte';
	import AccountSessions from '#lib/AccountSessions.svelte';
</script>

<svelte:head>
	<title>Account · Fabled Librarian</title>
</svelte:head>

<PageHeader title="Account"
	>The Android app, reading apps for your ebooks, your languages, the Hardcover account your reading
	syncs to, where you are signed in, and your password.</PageHeader
>
<!-- First, because it is what a phone comes here for, and the menu's "Get the Android app" lands on it. -->
<AndroidApp />
<ReadingApps />
<AccountLanguages />
<HardcoverAccount />
<AccountSessions />
<AccountPassword />
