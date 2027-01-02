package main

import (
	"strings"

	"apk-launcher/internal/hostabi"
)

const gmsTasks = "com/google/android/gms/tasks/"

// newDoneTask is a Task of the Google services that has succeeded with result:
// it tells its listeners so right away.
func newDoneTask(result uintptr) uintptr {
	task := hostabi.NewFakeObject(gmsTasks + "Task")
	hostabi.SetObjectMethodResult(task, "isSuccessful", 1)
	hostabi.SetObjectMethodResult(task, "isComplete", 1)
	hostabi.SetObjectMethodResult(task, "isCanceled", 0)
	hostabi.SetObjectMethodResult(task, "getResult", result)
	return task
}

// failedTasks holds the exception of every Task that has failed.
var failedTasks = map[uintptr]uintptr{}

// newFailedTask is a Task of the Google services that has failed with exception.
func newFailedTask(exception uintptr) uintptr {
	task := newDoneTask(0)
	hostabi.SetObjectMethodResult(task, "isSuccessful", 0)
	hostabi.SetObjectMethodResult(task, "getException", exception)
	failedTasks[task] = exception
	return task
}

// taskTells reports whether a listener of this kind hears from a finished task.
func taskTells(iface string, failed bool) bool {
	switch iface {
	case "OnSuccessListener":
		return !failed
	case "OnFailureListener":
		return failed
	}
	return iface == "OnCompleteListener"
}

// seedIntegrity answers Google's Play Integrity check truthfully: this is not
// a phone with Google Play, so there is no verdict. Games wait for an answer.
func seedIntegrity() {
	const integrity = "com/google/android/play/core/integrity/"
	const notAvailable = -1 // IntegrityErrorCode.API_NOT_AVAILABLE
	fail := func(class string) uintptr {
		e := hostabi.NewFakeObject(integrity + class)
		msg := hostabi.NewJavaString("-1: Integrity API error (-1): Integrity API is not available.")
		hostabi.SetObjectMethodResult(e, "getErrorCode", uintptr(0xffffffff&notAvailable))
		hostabi.SetObjectMethodResult(e, "getMessage", msg)
		hostabi.SetObjectMethodResult(e, "toString", msg)
		return newFailedTask(e)
	}
	request := func(class string) {
		builder := hostabi.NewFakeObject(integrity + class + "$Builder")
		hostabi.SetFakeMethodResult(integrity+class, "builder", builder)
		for _, m := range []string{"setNonce", "setCloudProjectNumber", "setRequestHash"} {
			hostabi.SetFakeMethodResult(integrity+class+"$Builder", m, builder)
		}
		hostabi.SetFakeMethodResult(integrity+class+"$Builder", "build", hostabi.NewFakeObject(integrity+class))
	}
	request("IntegrityTokenRequest")
	request("StandardIntegrityManager$PrepareIntegrityTokenRequest")
	factory := integrity + "IntegrityManagerFactory"
	hostabi.SetFakeMethodResult(factory, "create", hostabi.NewFakeObject(integrity+"IntegrityManager"))
	hostabi.SetFakeMethodResult(factory, "createStandard", hostabi.NewFakeObject(integrity+"StandardIntegrityManager"))
	hostabi.SetFakeMethodResult(integrity+"IntegrityManager", "requestIntegrityToken", fail("IntegrityServiceException"))
	hostabi.SetFakeMethodResult(integrity+"StandardIntegrityManager", "prepareIntegrityToken", fail("StandardIntegrityException"))
}

// seedPlayGames answers Google Play Games' plugin for Unity: nobody is signed
// in, and signing in does not work, as on a phone without Google's services.
func seedPlayGames() {
	listen := func(method, iface, name, sig string, arg func(task uintptr) uintptr) {
		hostabi.SetFakeMethodCallFunc(gmsTasks+"Task", method, func(task uintptr, s string, a [3]uintptr) uintptr {
			listener := a[0]
			if params, _, _ := strings.Cut(s, ")"); strings.Count(params, ";") > 1 {
				listener = a[1] // after an Activity or Executor
			}
			_, failed := failedTasks[task]
			if arg != nil && taskTells(iface, failed) {
				world.main.post(0, func() { invokeProxy(listener, gmsTasks+iface, name, sig, []uintptr{arg(task)}) })
			}
			return task
		})
	}
	results := map[uintptr]uintptr{}
	listen("addOnSuccessListener", "OnSuccessListener", "onSuccess", "(Ljava/lang/Object;)V", func(task uintptr) uintptr { return results[task] })
	listen("addOnCompleteListener", "OnCompleteListener", "onComplete", "(L"+gmsTasks+"Task;)V", func(task uintptr) uintptr { return task })
	listen("addOnFailureListener", "OnFailureListener", "onFailure", "(Ljava/lang/Exception;)V", func(task uintptr) uintptr { return failedTasks[task] })
	listen("addOnCanceledListener", "", "", "", nil)

	const games = "com/google/android/gms/games/"
	answer := hostabi.NewFakeObject(games + "AuthenticationResult")
	hostabi.SetFakeMethodResult(games+"AuthenticationResult", "isAuthenticated", 0)
	task := newDoneTask(answer)
	results[task] = answer
	hostabi.SetFakeMethodResult(games+"PlayGamesSdk", "initialize", 0)
	hostabi.SetFakeMethodResult(games+"PlayGames", "getGamesSignInClient", hostabi.NewFakeObject(games+"GamesSignInClient"))
	hostabi.SetFakeMethodResult(games+"GamesSignInClient", "isAuthenticated", task)
	hostabi.SetFakeMethodResult(games+"GamesSignInClient", "signIn", task)
}
